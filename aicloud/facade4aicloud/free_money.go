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

type freeAdmission struct {
	settings             *dbo4aicloud.FreeMoneySettingsDbo
	person, global       *dbo4aicloud.FreeMoneyMonthDbo
	personRec, globalRec record.Record
	personalLimit        int64
}

func reserveMoney(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest, paid *paidAdmission, free *freeAdmission) error {
	if err := reservePaidMoney(ctx, tx, req, paid); err != nil {
		return err
	}
	return reserveFreeMoney(ctx, tx, req, free)
}

func markGuardedFirstPeriod(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest, rec record.Record, person *dbo4aicloud.QuestionPersonDbo, found bool) error {
	if !req.RequireMoney || found {
		return nil
	}
	*person = dbo4aicloud.QuestionPersonDbo{
		V: dbo4aicloud.PersonVersion, Product: req.Product, UserID: req.UserID,
		FirstPeriodID: req.PeriodID, FirstAt: req.Now.UTC(),
	}
	return tx.Set(ctx, rec)
}

func validateFreeRequest(req aicloud.AdmitRequest) error {
	if req.PaidMoney != nil && req.FreeMoney != nil || (!req.RequireMoney && (req.PaidMoney != nil || req.FreeMoney != nil)) {
		return errors.New("aicloud: incompatible money intents")
	}
	if !req.RequireMoney || req.FreeMoney == nil {
		return nil
	}
	m := req.FreeMoney
	if !m.Proven || m.Product != req.Product || m.UserID != req.UserID || m.AccountID != req.AccountID ||
		m.PeriodID != req.PeriodID || m.ModelID == "" || m.BoundID == "" || m.MaxMicroEUR <= 0 ||
		len(req.MoneyCounterKeys) != 2 || m.SettingsKey == nil {
		return aicloud.ErrFreeMoneyUnresolved
	}
	settings, err := counterPath(m.SettingsKey)
	if err != nil {
		return err
	}
	person, err := counterPath(m.PersonCounterKey)
	if err != nil {
		return err
	}
	global, err := counterPath(m.GlobalCounterKey)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(settings, person) || reflect.DeepEqual(settings, global) || reflect.DeepEqual(person, global) {
		return aicloud.ErrFreeMoneyUnresolved
	}
	for i, want := range [][]dbo4aicloud.CounterSegment{person, global} {
		got, err := counterPath(req.MoneyCounterKeys[i])
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(want, got) {
			return aicloud.ErrFreeMoneyUnresolved
		}
	}
	return nil
}

func loadFreeAdmission(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest, firstPeriod string) (*freeAdmission, error) {
	if req.FreeMoney == nil {
		return nil, nil
	}
	m := req.FreeMoney
	settingsRec := record.NewRecordWithData(m.SettingsKey, &dbo4aicloud.FreeMoneySettingsDbo{})
	settings := settingsRec.Data().(*dbo4aicloud.FreeMoneySettingsDbo)
	found, err := load(ctx, tx, settingsRec, settings)
	if err != nil || !found || settings.Product != req.Product {
		return nil, unresolvedFree(err)
	}
	a := &freeAdmission{settings: settings}
	a.personalLimit = settings.LaterMicroEUR
	if firstPeriod == "" || firstPeriod == req.PeriodID {
		a.personalLimit = settings.FirstMicroEUR
	}
	if a.personalLimit <= 0 || settings.GlobalMicroEUR <= 0 {
		return nil, aicloud.ErrFreeMoneyUnresolved
	}
	a.personRec = record.NewRecordWithData(m.PersonCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{})
	a.person = a.personRec.Data().(*dbo4aicloud.FreeMoneyMonthDbo)
	found, err = load(ctx, tx, a.personRec, a.person)
	if err != nil {
		return nil, unresolvedFree(err)
	}
	if !found {
		*a.person = dbo4aicloud.FreeMoneyMonthDbo{V: dbo4aicloud.FreeMoneyVersion, Scope: "person", Product: req.Product, UserID: req.UserID, PeriodID: req.PeriodID}
	} else if a.person.Scope != "person" || a.person.Product != req.Product || a.person.UserID != req.UserID || a.person.PeriodID != req.PeriodID {
		return nil, aicloud.ErrFreeMoneyUnresolved
	}
	a.globalRec = record.NewRecordWithData(m.GlobalCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{})
	a.global = a.globalRec.Data().(*dbo4aicloud.FreeMoneyMonthDbo)
	found, err = load(ctx, tx, a.globalRec, a.global)
	if err != nil {
		return nil, unresolvedFree(err)
	}
	if !found {
		*a.global = dbo4aicloud.FreeMoneyMonthDbo{V: dbo4aicloud.FreeMoneyVersion, Scope: "global", Product: req.Product, PeriodID: req.PeriodID}
	} else if a.global.Scope != "global" || a.global.Product != req.Product || a.global.PeriodID != req.PeriodID {
		return nil, aicloud.ErrFreeMoneyUnresolved
	}
	return a, nil
}

func unresolvedFree(err error) error {
	if err == nil {
		return aicloud.ErrFreeMoneyUnresolved
	}
	return fmt.Errorf("%w: %v", aicloud.ErrFreeMoneyUnresolved, err)
}

func freeRoom(req aicloud.AdmitRequest, a *freeAdmission, res *aicloud.AdmitResult) bool {
	if a == nil {
		return true
	}
	maxCost := req.FreeMoney.MaxMicroEUR
	for _, item := range []struct {
		counter *dbo4aicloud.FreeMoneyMonthDbo
		limit   int64
	}{
		{a.person, a.personalLimit}, {a.global, a.settings.GlobalMicroEUR},
	} {
		c := item.counter
		if c.Frozen || c.SettledMicroEUR > item.limit || c.OutstandingMicroEUR > item.limit-c.SettledMicroEUR ||
			maxCost > item.limit-c.SettledMicroEUR-c.OutstandingMicroEUR {
			res.Admitted, res.Refusal, res.Capped = false, aicloud.ReasonMonthly, true
			return false
		}
	}
	return true
}

func reserveFreeMoney(ctx context.Context, tx dal.ReadwriteTransaction, req aicloud.AdmitRequest, a *freeAdmission) error {
	if a == nil {
		return nil
	}
	a.person.OutstandingMicroEUR += req.FreeMoney.MaxMicroEUR
	a.global.OutstandingMicroEUR += req.FreeMoney.MaxMicroEUR
	if err := tx.Set(ctx, a.personRec); err != nil {
		return err
	}
	return tx.Set(ctx, a.globalRec)
}

func sameFreeIntent(call *dbo4aicloud.QuestionCallDbo, req aicloud.AdmitRequest) (bool, error) {
	if req.FreeMoney == nil {
		return call.FreeMoney == nil, nil
	}
	if call.FreeMoney == nil {
		return false, nil
	}
	settings, err := counterPath(req.FreeMoney.SettingsKey)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(call.FreeMoney.Settings, settings) &&
		call.FreeMoney.ModelID == req.FreeMoney.ModelID && call.FreeMoney.BoundID == req.FreeMoney.BoundID &&
		call.FreeMoney.MaxMicroEUR == req.FreeMoney.MaxMicroEUR, nil
}

// SettleFreeMoney updates both original admission-month counters atomically.
// Above-bound representable bills commit first and report a breach only after commit.
func (s *QuestionStore) SettleFreeMoney(ctx context.Context, req aicloud.FreeMoneySettlement) error {
	if req.CallID == "" || req.FinalCostMicroEUR < 0 {
		return aicloud.ErrFreeMoneyUnresolved
	}
	if !req.FinalKnown {
		return nil
	}
	breached := false
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		breached = false // a previous, aborted callback must not leak a result
		callRec := newCallRecord(req.CallID)
		call := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
		found, err := load(ctx, tx, callRec, call)
		if err != nil || !found || call.FreeMoney == nil || len(call.MoneyCounters) != 2 {
			return unresolvedFree(err)
		}
		money := call.FreeMoney
		if money.State != "reserved" {
			if money.SettledMicroEUR != req.FinalCostMicroEUR {
				return aicloud.ErrFreeMoneyUnresolved
			}
			breached = money.State == "breached"
			return nil
		}
		counters := [2]*dbo4aicloud.FreeMoneyMonthDbo{}
		records := [2]record.Record{}
		for i, scope := range []string{"person", "global"} {
			records[i] = record.NewRecordWithData(keyFromPath(call.MoneyCounters[i].Segments), &dbo4aicloud.FreeMoneyMonthDbo{})
			counters[i] = records[i].Data().(*dbo4aicloud.FreeMoneyMonthDbo)
			found, err = load(ctx, tx, records[i], counters[i])
			if err != nil || !found {
				return unresolvedFree(err)
			}
			c := counters[i]
			if c.Scope != scope || c.Product != call.Product || c.PeriodID != call.AdmissionPeriodID ||
				(scope == "person" && c.UserID != call.UserID) ||
				c.OutstandingMicroEUR < money.MaxMicroEUR || req.FinalCostMicroEUR > math.MaxInt64-c.SettledMicroEUR {
				return aicloud.ErrFreeMoneyUnresolved
			}
		}
		for _, c := range counters {
			c.OutstandingMicroEUR -= money.MaxMicroEUR
			c.SettledMicroEUR += req.FinalCostMicroEUR
			if req.FinalCostMicroEUR > money.MaxMicroEUR {
				c.Frozen = true
			}
		}
		money.SettledMicroEUR, money.State = req.FinalCostMicroEUR, "settled"
		if req.FinalCostMicroEUR > money.MaxMicroEUR {
			money.State, breached = "breached", true
		}
		if err := tx.Set(ctx, callRec); err != nil {
			return unresolvedFree(err)
		}
		for _, rec := range records {
			if err := tx.Set(ctx, rec); err != nil {
				return unresolvedFree(err)
			}
		}
		return nil
	})
	if err != nil {
		return s.classify(err)
	}
	if breached {
		return aicloud.ErrFreeMoneyBreached
	}
	return nil
}
