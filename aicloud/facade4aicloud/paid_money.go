// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

// paidAdmission is loaded in QuestionStore.Admit's existing transaction, before
// any writes. Its keys come from a fake for now; no production path is chosen.
type paidAdmission struct {
	monthRec record.Record
	month    *dbo4aicloud.PaidMoneyMonthDbo
}

func validatePaidRequest(req aicloud.AdmitRequest) error {
	if !req.RequireMoney || req.FreeMoney != nil {
		if req.PaidMoney != nil {
			return errors.New("aicloud: paid money intent without required guard")
		}
		return nil
	}
	m := req.PaidMoney
	if m == nil || !m.Proven || m.Mode == "" || m.ModelID == "" || m.BoundID == "" ||
		m.FenceKey == nil || m.CounterKey == nil || m.BasisRevision < 1 || m.MaxMicroEUR <= 0 ||
		len(req.MoneyCounterKeys) != 1 {
		return aicloud.ErrPaidBasisUnresolved
	}
	want, err := counterPath(m.CounterKey)
	if err != nil {
		return err
	}
	got, err := counterPath(req.MoneyCounterKeys[0])
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(got, want) {
		return errors.New("aicloud: paid money counter differs from admission reference")
	}
	_, err = counterPath(m.FenceKey)
	return err
}

func loadPaidAdmission(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest) (*paidAdmission, error) {
	if !req.RequireMoney || req.FreeMoney != nil {
		return nil, nil
	}
	m := req.PaidMoney
	fenceRec := record.NewRecordWithData(m.FenceKey, &dbo4aicloud.PaidMoneyFenceDbo{})
	fence := fenceRec.Data().(*dbo4aicloud.PaidMoneyFenceDbo)
	found, err := load(ctx, tx, fenceRec, fence)
	if err != nil {
		return nil, err
	}
	if !found || fence.Mode != m.Mode || fence.AccountID != req.AccountID || fence.Unresolved ||
		fence.IngestEpoch != fence.ReconciledEpoch {
		return nil, aicloud.ErrPaidBasisUnresolved
	}
	monthRec := record.NewRecordWithData(m.CounterKey, &dbo4aicloud.PaidMoneyMonthDbo{})
	month := monthRec.Data().(*dbo4aicloud.PaidMoneyMonthDbo)
	found, err = load(ctx, tx, monthRec, month)
	if err != nil {
		return nil, err
	}
	if !found || month.Mode != m.Mode || month.AccountID != req.AccountID || month.PeriodID != req.PeriodID ||
		month.BasisRevision != m.BasisRevision || month.BasisMicroEUR <= 0 {
		return nil, aicloud.ErrPaidBasisUnresolved
	}
	return &paidAdmission{monthRec: monthRec, month: month}, nil
}

func paidRoom(req aicloud.AdmitRequest, paid *paidAdmission, res *aicloud.AdmitResult) bool {
	if paid == nil {
		return true
	}
	month := paid.month
	cap := month.BasisMicroEUR / 2
	maxCost := req.PaidMoney.MaxMicroEUR
	if month.Frozen || month.SettledMicroEUR > cap || month.OutstandingMicroEUR > cap-month.SettledMicroEUR ||
		maxCost > cap-month.SettledMicroEUR-month.OutstandingMicroEUR {
		res.Admitted = false
		res.Refusal, res.Capped = aicloud.ReasonMonthly, true
		return false
	}
	return true
}

func reservePaidMoney(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest, paid *paidAdmission) error {
	if paid == nil {
		return nil
	}
	paid.month.OutstandingMicroEUR += req.PaidMoney.MaxMicroEUR // paidRoom proved this fits the cap
	return tx.Set(ctx, paid.monthRec)
}

// SettlePaidMoney updates the same call record and original admission-month
// counter. Unknown final billing does not release any liability. Above-bound
// billing books its full cost and freezes further admissions; it is a failed
// maximum-cost proof, not a successful 50% guarantee.
func (s *QuestionStore) SettlePaidMoney(ctx context.Context, req aicloud.PaidMoneySettlement) error {
	if req.CallID == "" || req.FinalCostMicroEUR < 0 {
		return errors.New("aicloud: invalid paid settlement")
	}
	if !req.FinalKnown {
		return nil
	}
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		callRec := newCallRecord(req.CallID)
		call := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
		found, err := load(ctx, tx, callRec, call)
		if err != nil {
			return err
		}
		if !found || call.PaidMoney == nil || len(call.MoneyCounters) != 1 {
			return errors.New("aicloud: paid call not found")
		}
		money := call.PaidMoney
		if money.State != "reserved" {
			if money.SettledMicroEUR == req.FinalCostMicroEUR {
				return nil // exact duplicate callback
			}
			return errors.New("aicloud: conflicting paid settlement")
		}
		monthRec := record.NewRecordWithData(keyFromPath(call.MoneyCounters[0].Segments), &dbo4aicloud.PaidMoneyMonthDbo{})
		month := monthRec.Data().(*dbo4aicloud.PaidMoneyMonthDbo)
		found, err = load(ctx, tx, monthRec, month)
		if err != nil {
			return err
		}
		if !found || month.Mode != money.Mode || month.AccountID != call.AccountID ||
			month.PeriodID != call.AdmissionPeriodID || month.OutstandingMicroEUR < money.MaxMicroEUR ||
			req.FinalCostMicroEUR > math.MaxInt64-month.SettledMicroEUR {
			return errors.New("aicloud: paid settlement counter is inconsistent")
		}
		month.OutstandingMicroEUR -= money.MaxMicroEUR
		month.SettledMicroEUR += req.FinalCostMicroEUR
		money.SettledMicroEUR = req.FinalCostMicroEUR
		money.State = "settled"
		if req.FinalCostMicroEUR > money.MaxMicroEUR {
			money.State, month.Frozen = "breached", true
		}
		if err = tx.Set(ctx, callRec); err != nil {
			return err
		}
		return tx.Set(ctx, monthRec)
	})
	return s.classify(err)
}

func samePaidIntent(call *dbo4aicloud.QuestionCallDbo, req aicloud.AdmitRequest) (bool, error) {
	if req.FreeMoney != nil {
		return call.PaidMoney == nil, nil
	}
	if call.Intent.MoneyRequired != req.RequireMoney {
		return false, nil
	}
	if !req.RequireMoney {
		return call.PaidMoney == nil, nil
	}
	// A stored MoneyRequired call without PaidMoney failed QuestionCallDbo.Validate
	// while loading and cannot reach this comparison.
	fence, err := counterPath(req.PaidMoney.FenceKey)
	if err != nil {
		return false, err
	}
	m := req.PaidMoney
	old := call.PaidMoney
	return reflect.DeepEqual(old.Fence, fence) && old.Mode == m.Mode && old.ModelID == m.ModelID &&
		old.BoundID == m.BoundID && old.BasisRevision == m.BasisRevision && old.MaxMicroEUR == m.MaxMicroEUR, nil
}

func paidRefusalError(err error) error {
	if errors.Is(err, aicloud.ErrPaidBasisUnresolved) {
		return fmt.Errorf("%w: no confirmed money basis or proven bound", err)
	}
	return err
}
