package facade4wallet

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ExecuteProviderWallet owns exactly one native transaction. Its trusted
// participant is called again with fresh native/Paymentus facts on each retry.
func ExecuteProviderWallet(ctx facade.ContextWithUser, req ProviderWalletRequest, p ProviderWalletParticipant) (ProviderWalletOutcome, error) {
	if err := req.validate(); err != nil {
		return ProviderWalletOutcome{}, err
	}
	if p == nil {
		return ProviderWalletOutcome{}, ErrProviderWalletEvidence
	}
	user := ctx.User()
	var result ProviderWalletOutcome
	err := facade.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		result, err = ExecuteProviderWalletTx(facade.NewContextWithUser(c, user), tx, req, p)
		return err
	})
	if err != nil {
		return ProviderWalletOutcome{}, err
	}
	return result, nil
}

// ExecuteProviderWalletTx participates in an explicit OWNING native transaction:
// it loads one fresh user through RunUserWorkerTx and performs one final user
// update. Do not wrap it in another user worker or invoke ordinary wallet facades
// from the participant. Paymentus reads finish in Prepare; Commit is writes-only.
func ExecuteProviderWalletTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, req ProviderWalletRequest, p ProviderWalletParticipant) (ProviderWalletOutcome, error) {
	if err := req.validate(); err != nil {
		return ProviderWalletOutcome{}, err
	}
	if p == nil {
		return ProviderWalletOutcome{}, ErrProviderWalletEvidence
	}
	var result ProviderWalletOutcome
	err := dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(c facade.ContextWithUser, t dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		// Match native Firestore timestamp precision before opaque per-event planning.
		params.Started = params.Started.UTC().Truncate(time.Microsecond)
		staged, err := readProviderWallet(c, t, params, req)
		if err != nil {
			return err
		}
		facts := staged.facts(req, params)
		plan, err := p.Prepare(c, providerWalletReadSession{t}, facts)
		if err != nil {
			return err
		}
		if len(plan.Evidence) == 0 || plan.Commit == nil {
			return ErrProviderWalletEvidence
		}
		result, err = staged.applyPlan(req, plan, params)
		if err != nil {
			return err
		}
		// Every native and participant read has finished. Only writes follow.
		if err = staged.write(c, t); err != nil {
			return err
		}
		return plan.Commit(c, providerWalletWriteSession{t}, cloneProviderOutcome(result))
	})
	if err != nil {
		return ProviderWalletOutcome{}, err
	}
	return result, nil
}

type providerRecord struct {
	record record.Record
	exists bool
}
type providerWalletStage struct {
	markers             map[string]walletMoveIdempotencyDbo
	state               dbo4wallet.ProviderWalletState
	stateRecord         providerRecord
	event               *dbo4wallet.ProviderWalletEvent
	eventRecord         providerRecord
	fullEvent           *dbo4wallet.ProviderWalletEvent
	fullRecord          providerRecord
	pending             *dbo4wallet.ProviderWalletEvent
	pendingRecord       providerRecord
	outflow, absorption *ProviderWalletMove
	loaded              map[string]*ProviderWalletMove
	before, item        dbo4wallet.WalletItem
	spec                dbo4wallet.ScopeSpec
	scoped              bool
	writes              []providerWrite
}
type providerWrite struct {
	record record.Record
	insert bool
}

func providerGet(ctx context.Context, tx dal.ReadSession, r record.Record) (bool, error) {
	if err := tx.Get(ctx, r); err != nil {
		if record.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func readProviderWallet(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req ProviderWalletRequest) (*providerWalletStage, error) {
	if req.Source.CustomerID != params.User.ID {
		return nil, ErrProviderWalletConflict
	}
	s := &providerWalletStage{loaded: make(map[string]*ProviderWalletMove), before: params.User.Data.Wallet[req.Source.Currency]}
	s.item = s.before
	if s.item.Balance == math.MinInt {
		return nil, ErrProviderWalletEvidence
	}
	s.scoped = dbo4wallet.IsScopedCurrency(req.Source.Currency)
	if s.scoped {
		var err error
		s.spec, err = dbo4wallet.ValidateScopeMove(req.Source.Currency, req.Source.OutflowOperation)
		if err != nil {
			return nil, err
		}
		if req.Action == dbo4wallet.ProviderWalletOutflow && isRequestedWithdrawalOperation(req.Source.OutflowOperation) && !s.spec.RefundableToOriginalMethod {
			return nil, dbo4wallet.ErrScopedCurrencyNotAllowed
		}
		if req.Action == dbo4wallet.ProviderWalletAbsorption {
			if _, err = dbo4wallet.ValidateScopeMove(req.Source.Currency, dbo4wallet.OpCmCredit); err != nil {
				return nil, err
			}
		}
	}
	state := new(dbo4wallet.ProviderWalletState)
	r := record.NewRecordWithData(dal4wallet.NewProviderWalletStateKey(params.User.ID, req.Source.OutflowKey), state)
	exists, err := providerGet(ctx, tx, r)
	if err != nil {
		return nil, err
	}
	s.stateRecord = providerRecord{r, exists}
	if exists {
		if state.Source != req.Source || state.Returned < 0 || state.Returned > req.Source.Amount || state.ClawedBack < 0 || state.ClawedBack > state.Returned {
			return nil, ErrProviderWalletConflict
		}
		s.state = *state
	} else {
		s.state.Source = req.Source
	}
	s.event, s.eventRecord, err = loadProviderEvent(ctx, tx, params.User.ID, req.EventKey)
	if err != nil {
		return nil, err
	}
	if s.event != nil && !s.stateRecord.exists {
		return nil, ErrProviderWalletEvidence
	}
	if s.event != nil && (s.event.Source != req.Source || s.event.Action != req.Action || s.event.Key != req.EventKey || s.event.TargetReturned != req.TargetReturned) {
		return nil, ErrProviderWalletConflict
	}
	if req.EventKey == req.Source.FullReturnKey {
		s.fullEvent, s.fullRecord = s.event, s.eventRecord
	} else {
		s.fullEvent, s.fullRecord, err = loadProviderEvent(ctx, tx, params.User.ID, req.Source.FullReturnKey)
		if err != nil {
			return nil, err
		}
	}
	if s.fullEvent != nil && (s.fullEvent.Source != req.Source || s.fullEvent.Key != req.Source.FullReturnKey) {
		return nil, ErrProviderWalletConflict
	}
	s.outflow, err = s.loadMove(ctx, tx, params.User.ID, req.Source.OutflowKey)
	if err != nil {
		return nil, err
	}
	if s.outflow != nil {
		expectedKind := "provider_outflow"
		if isRequestedWithdrawalOperation(req.Source.OutflowOperation) {
			expectedKind = "withdraw"
		}
		if s.markers[req.Source.OutflowKey].Kind != expectedKind || s.markers[req.Source.OutflowKey].Amount != req.Source.Amount {
			return nil, ErrProviderWalletEvidence
		}
		if err = validateProviderOutflow(req.Source, s.outflow); err != nil {
			return nil, err
		}
		if s.state.OutflowTransactionID != "" && s.state.OutflowTransactionID != s.outflow.TransactionID {
			return nil, ErrProviderWalletConflict
		}
		s.state.OutflowTransactionID = s.outflow.TransactionID
	} else if s.state.OutflowTransactionID != "" {
		return nil, ErrProviderWalletEvidence
	}
	absorptionKey := s.state.AbsorptionKey
	if req.OriginalAbsorptionKey != "" {
		if absorptionKey != "" && absorptionKey != req.OriginalAbsorptionKey {
			return nil, ErrProviderWalletConflict
		}
		absorptionKey = req.OriginalAbsorptionKey
	}
	if absorptionKey != "" {
		s.absorption, err = s.loadMove(ctx, tx, params.User.ID, absorptionKey)
		if err != nil {
			return nil, err
		}
		if s.markers[absorptionKey].Kind != "credit" || s.markers[absorptionKey].Amount != req.Source.Amount {
			return nil, ErrProviderWalletEvidence
		}
		if s.outflow == nil || s.absorption == nil || !validProviderAbsorption(req.Source, s.absorption) {
			return nil, ErrProviderWalletEvidence
		}
		s.state.AbsorptionKey = absorptionKey
	}
	if s.state.PendingFullReturnKey != "" {
		if s.state.PendingFullReturnKey != req.Source.FullReturnKey || s.state.Returned != 0 {
			return nil, ErrProviderWalletConflict
		}
		s.pending, s.pendingRecord = s.fullEvent, s.fullRecord
		if s.pending == nil || validateStoredProviderEvent(s.pending) != nil || s.pending.Status != dbo4wallet.ProviderWalletDeferred || s.pending.Source != req.Source || s.pending.Action != dbo4wallet.ProviderWalletFullReturn {
			return nil, ErrProviderWalletEvidence
		}
	}
	// Read all potentially touched native identities and rows before planning/writes.
	keys := []string{req.EventKey, req.Source.FullReturnKey, providerCorrectionKey(req)}
	if s.pending != nil {
		keys = append(keys, req.Source.CorrectionKey)
	}
	for _, key := range keys {
		if _, err = s.loadMove(ctx, tx, params.User.ID, key); err != nil {
			return nil, err
		}
	}
	if s.event != nil {
		if s.event.Status != dbo4wallet.ProviderWalletDeferred && s.event.Status != dbo4wallet.ProviderWalletApplied {
			return nil, ErrProviderWalletEvidence
		}
		if validateStoredProviderEvent(s.event) != nil {
			return nil, ErrProviderWalletEvidence
		}
		if s.event.Status == dbo4wallet.ProviderWalletApplied {
			if err = s.readStoredMoves(ctx, tx, params.User.ID, s.event); err != nil {
				return nil, err
			}
			return s, nil
		}
	}
	if req.Action == dbo4wallet.ProviderWalletAbsorption && req.ExpectedSeq == nil {
		return nil, dbo4wallet.ErrWalletStale
	}
	if req.ExpectedSeq != nil && *req.ExpectedSeq != s.before.Seq {
		return nil, dbo4wallet.ErrWalletStale
	}
	if req.Action == dbo4wallet.ProviderWalletBankTranche && s.pending != nil {
		return nil, ErrProviderWalletConflict
	}
	if req.Action == dbo4wallet.ProviderWalletBankTranche && s.outflow == nil {
		return nil, ErrProviderWalletOutflowMissing
	}
	if req.Action == dbo4wallet.ProviderWalletAbsorption && (s.outflow == nil || s.absorption != nil || s.state.Returned != 0 || s.state.PendingFullReturnKey != "") {
		return nil, ErrProviderWalletConflict
	}
	if req.Action != dbo4wallet.ProviderWalletOutflow && s.loaded[req.EventKey] != nil {
		return nil, ErrProviderWalletEvidence
	}
	if req.Action == dbo4wallet.ProviderWalletOutflow && s.outflow == nil {
		next, err := checkNextSeq(s.item.Seq)
		if err != nil {
			return nil, err
		}
		kind := moveProviderOutflow
		if isRequestedWithdrawalOperation(req.Source.OutflowOperation) {
			kind = moveWithdraw
		}
		item, dbo, _, err := calculateWalletMove(WalletMoveRequest{Currency: req.Source.Currency, Amount: req.Source.Amount, Operation: req.Source.OutflowOperation, Ref: req.Source.OutflowRef}, kind, s.spec, s.scoped, s.item, next)
		if err != nil {
			return nil, err
		}
		if item.Balance == math.MinInt {
			return nil, ErrProviderWalletEvidence
		}
		dbo.CreatedAt = params.Started
		s.item = item
		s.outflow = providerMove(req.Source.OutflowKey, req.Source.OutflowKey, dbo)
		s.state.OutflowTransactionID = s.outflow.TransactionID
	}
	return s, nil
}

func loadProviderEvent(ctx context.Context, tx dal.ReadSession, user, key string) (*dbo4wallet.ProviderWalletEvent, providerRecord, error) {
	d := new(dbo4wallet.ProviderWalletEvent)
	r := record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(user, key), d)
	exists, err := providerGet(ctx, tx, r)
	if !exists || err != nil {
		return nil, providerRecord{r, exists}, err
	}
	return d, providerRecord{r, true}, nil
}

func (s *providerWalletStage) loadMove(ctx context.Context, tx dal.ReadSession, user, key string) (*ProviderWalletMove, error) {
	if v, ok := s.loaded[key]; ok {
		return v, nil
	}
	idx := record.NewRecordWithData(newWalletIdempotencyKey(user, key), new(walletMoveIdempotencyDbo))
	exists, err := providerGet(ctx, tx, idx)
	if err != nil {
		return nil, err
	}
	if !exists {
		direct := dal4wallet.NewTransactionEntry(user, key, new(dbo4wallet.WalletTransactionDbo))
		collision, err := tx.Exists(ctx, direct.Key)
		if err != nil {
			return nil, err
		}
		if collision {
			return nil, ErrProviderWalletEvidence
		}
		s.loaded[key] = nil
		return nil, nil
	}
	marker := idx.Data().(*walletMoveIdempotencyDbo)
	if s.markers == nil {
		s.markers = make(map[string]walletMoveIdempotencyDbo)
	}
	s.markers[key] = *marker
	if marker.TransactionID == "" {
		return nil, ErrProviderWalletEvidence
	}
	entry := dal4wallet.NewTransactionEntry(user, marker.TransactionID, new(dbo4wallet.WalletTransactionDbo))
	if err = tx.Get(ctx, entry.Record); err != nil {
		return nil, err
	}
	magnitude := entry.Data.Amount
	if magnitude < 0 {
		if magnitude == math.MinInt {
			return nil, ErrProviderWalletEvidence
		}
		magnitude = -magnitude
	}
	if marker.Kind != "provider_return_alias" && marker.Amount != magnitude {
		return nil, ErrProviderWalletEvidence
	}
	if marker.Currency != entry.Data.Currency || marker.Operation != entry.Data.Operation || entry.Data.Result == nil || entry.Data.Validate() != nil {
		return nil, ErrProviderWalletEvidence
	}
	if !validProviderWalletResult(entry.Data) {
		return nil, ErrProviderWalletEvidence
	}
	v := providerMove(key, entry.ID, entry.Data)
	s.loaded[key] = v
	return v, nil
}

// A complete receipt is mandatory for owning money composition. Ordinary
// historical no-op replay can separately preserve an explicitly absent receipt.
func validProviderWalletResult(d *dbo4wallet.WalletTransactionDbo) bool {
	r := d.Result
	w := dbo4wallet.WalletItem{Balance: r.Balance, Held: r.Held, CashIn: r.CashIn, CashOut: r.CashOut, Seq: r.Seq}
	if r.Balance == math.MinInt || r.Held < 0 || r.CashIn < 0 || r.CashOut < 0 || r.Seq <= 0 || r.Balance != d.Balance || r.Seq != d.Seq || r.Available != w.Available() || r.Overdrawn != d.Overdrawn || r.Recovered != d.Recovered {
		return false
	}
	return true
}

func validateProviderOutflow(source dbo4wallet.ProviderWalletSource, m *ProviderWalletMove) error {
	d := m.Data
	if d.Currency != source.Currency || d.Amount != -source.Amount || d.Operation != source.OutflowOperation || d.Ref != source.OutflowRef || d.Type != dbo4wallet.TransactionTypeDebit || d.Scope != dbo4wallet.ScopeProduct(source.Currency) {
		return ErrProviderWalletConflict
	}
	return nil
}
func validProviderAbsorption(source dbo4wallet.ProviderWalletSource, m *ProviderWalletMove) bool {
	prefix := "cm:wallet_withdrawal_absorbed:" + source.OutflowRef
	suffix, ok := strings.CutPrefix(m.IdempotencyKey, prefix)
	validSuffix := suffix == ""
	if suffix != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(suffix, "#a"))
		validSuffix = err == nil && n >= 2 && suffix == "#a"+strconv.Itoa(n)
	}
	return ok && validSuffix && m.Data.Operation == dbo4wallet.OpCmCredit && m.Data.Type == dbo4wallet.TransactionTypeCredit && m.Data.Currency == source.Currency && m.Data.Scope == dbo4wallet.ScopeProduct(source.Currency) && m.Data.Amount == source.Amount && m.Data.Ref == strings.TrimPrefix(m.IdempotencyKey, "cm:")
}

func providerMove(key, id string, d *dbo4wallet.WalletTransactionDbo) *ProviderWalletMove {
	c := *d
	if d.Result != nil {
		r := *d.Result
		c.Result = &r
	}
	return &ProviderWalletMove{IdempotencyKey: key, TransactionID: id, Data: c}
}
func providerCorrectionKey(req ProviderWalletRequest) string {
	if req.Action == dbo4wallet.ProviderWalletBankTranche {
		return req.Source.CorrectionKey + strings.TrimPrefix(req.EventKey, req.Source.FullReturnKey)
	}
	return req.Source.CorrectionKey
}
func (s *providerWalletStage) facts(req ProviderWalletRequest, p *dal4userus.UserWorkerParams) ProviderWalletFacts {
	if req.ExpectedSeq != nil {
		n := *req.ExpectedSeq
		req.ExpectedSeq = &n
	}
	f := ProviderWalletFacts{Request: req, Wallet: s.before, State: s.state, At: p.Started, StoredEvent: cloneProviderEvent(s.event), DeferredEvent: cloneProviderEvent(s.pending)}
	if s.outflow != nil {
		f.Outflow = providerMove(s.outflow.IdempotencyKey, s.outflow.TransactionID, &s.outflow.Data)
	}
	if s.absorption != nil {
		f.Absorption = providerMove(s.absorption.IdempotencyKey, s.absorption.TransactionID, &s.absorption.Data)
	}
	if s.event != nil {
		f.StoredMoves = s.eventMoves(s.event)
	}
	return f
}
func cloneProviderEvent(e *dbo4wallet.ProviderWalletEvent) *dbo4wallet.ProviderWalletEvent {
	if e == nil {
		return nil
	}
	c := *e
	c.Evidence = bytes.Clone(e.Evidence)
	c.DeferredEvidence = bytes.Clone(e.DeferredEvidence)
	return &c
}
func cloneProviderOutcome(o ProviderWalletOutcome) ProviderWalletOutcome {
	o.Event = *cloneProviderEvent(&o.Event)
	moves := make([]ProviderWalletMove, len(o.Moves))
	for i, m := range o.Moves {
		moves[i] = *providerMove(m.IdempotencyKey, m.TransactionID, &m.Data)
	}
	o.Moves = moves
	return o
}

// validateStoredProviderEvent checks the persisted receipt's closed native shape,
// independently of opaque participant evidence and today's wallet balance.
func validateStoredProviderEvent(e *dbo4wallet.ProviderWalletEvent) error {
	r := ProviderWalletRequest{Source: e.Source, Action: e.Action, EventKey: e.Key, TargetReturned: e.TargetReturned}
	if r.validate() != nil || e.Amount < 0 || e.Clawback < 0 || e.Clawback > e.Amount || e.AfterReturned-e.BeforeReturned != e.Amount {
		return ErrProviderWalletEvidence
	}
	if e.Status == dbo4wallet.ProviderWalletDeferred {
		if e.Action != dbo4wallet.ProviderWalletFullReturn || e.Amount != 0 || e.BeforeReturned != 0 || e.AfterReturned != 0 || e.OutflowRowID != "" || e.AbsorptionRowID != "" || e.ReturnRowID != "" || e.ReturnKey != "" || e.CorrectionRowID != "" || e.CorrectionMoveKey != "" || e.AliasOf != "" || !e.AppliedAt.IsZero() {
			return ErrProviderWalletEvidence
		}
		return nil
	}
	if e.Status != dbo4wallet.ProviderWalletApplied {
		return ErrProviderWalletEvidence
	}
	if (e.OutflowRowID != "") != (e.Action == dbo4wallet.ProviderWalletOutflow) || (e.AbsorptionRowID != "") != (e.Action == dbo4wallet.ProviderWalletAbsorption) {
		return ErrProviderWalletEvidence
	}
	returnKey := e.Key
	switch e.Action {
	case dbo4wallet.ProviderWalletAbsorption:
		if e.Amount != 0 || e.AliasOf != "" {
			return ErrProviderWalletEvidence
		}
	case dbo4wallet.ProviderWalletOutflow:
		returnKey = e.Source.FullReturnKey
		if e.AliasOf != "" || (e.Amount != 0 && (e.BeforeReturned != 0 || e.AfterReturned != e.Source.Amount)) {
			return ErrProviderWalletEvidence
		}
	default: // Full returns and admitted post-outflow bank tranches.
		if e.Amount == 0 || e.AfterReturned != e.TargetReturned {
			return ErrProviderWalletEvidence
		}
		if e.AliasOf != "" {
			if e.Action != dbo4wallet.ProviderWalletFullReturn || e.AliasOf != e.Source.FullReturnKey+":returned:"+strconv.Itoa(e.Source.Amount) {
				return ErrProviderWalletEvidence
			}
			returnKey = e.AliasOf
		} else if e.Action == dbo4wallet.ProviderWalletFullReturn && e.BeforeReturned != 0 {
			return ErrProviderWalletEvidence
		}
	}
	if e.Amount == 0 {
		if e.ReturnRowID != "" || e.ReturnKey != "" || e.CorrectionRowID != "" || e.CorrectionMoveKey != "" {
			return ErrProviderWalletEvidence
		}
		return nil
	}
	if e.ReturnRowID == "" || e.ReturnKey != returnKey {
		return ErrProviderWalletEvidence
	}
	correctionKey := e.Source.CorrectionKey + strings.TrimPrefix(returnKey, e.Source.FullReturnKey)
	if e.Clawback == 0 {
		if e.CorrectionRowID != "" || e.CorrectionMoveKey != "" {
			return ErrProviderWalletEvidence
		}
	} else if e.CorrectionRowID == "" || e.CorrectionMoveKey != correctionKey {
		return ErrProviderWalletEvidence
	}
	return nil
}

func (s *providerWalletStage) readStoredMoves(ctx context.Context, tx dal.ReadSession, user string, e *dbo4wallet.ProviderWalletEvent) error {
	if validateStoredProviderEvent(e) != nil || len(e.Evidence) == 0 || e.Clawback > s.state.ClawedBack || e.Source != s.state.Source || e.AfterReturned < e.BeforeReturned || e.AfterReturned > s.state.Source.Amount || e.AfterReturned > s.state.Returned || e.BeforeReturned < 0 {
		return ErrProviderWalletEvidence
	}
	for _, key := range []string{e.ReturnKey, e.CorrectionMoveKey} {
		if key != "" {
			if _, err := s.loadMove(ctx, tx, user, key); err != nil {
				return err
			}
		}
	}
	if e.OutflowRowID != "" && (s.outflow == nil || s.outflow.TransactionID != e.OutflowRowID) {
		return ErrProviderWalletEvidence
	}
	if e.AbsorptionRowID != "" && (s.absorption == nil || s.absorption.TransactionID != e.AbsorptionRowID) {
		return ErrProviderWalletEvidence
	}
	if e.ReturnRowID != "" {
		m := s.loaded[e.ReturnKey]
		if m == nil || m.TransactionID != e.ReturnRowID || m.Data.Operation != dbo4wallet.ProviderReturnOperation || m.Data.Amount != e.Amount || m.Data.Reverses != e.Source.OutflowKey || m.Data.Ref != e.ReturnKey || m.Data.Currency != e.Source.Currency || m.Data.Scope != dbo4wallet.ScopeProduct(e.Source.Currency) || m.Data.Type != dbo4wallet.TransactionTypeCredit || s.markers[e.ReturnKey].Kind != "provider_return" {
			return ErrProviderWalletEvidence
		}
	}
	if e.CorrectionRowID != "" {
		m := s.loaded[e.CorrectionMoveKey]
		if m == nil || s.absorption == nil || m.TransactionID != e.CorrectionRowID || m.Data.Operation != dbo4wallet.ProviderReturnCorrectionOperation || m.Data.Amount != -e.Clawback || m.Data.Reverses != s.absorption.IdempotencyKey || m.Data.Currency != e.Source.Currency || m.Data.Scope != dbo4wallet.ScopeProduct(e.Source.Currency) || m.Data.Type != dbo4wallet.TransactionTypeDebit || m.Data.Ref != "correction:"+s.absorption.Data.Ref+":"+e.ReturnKey || s.markers[e.CorrectionMoveKey].Kind != "provider_return_correction" {
			return ErrProviderWalletEvidence
		}
	}
	if e.AliasOf != "" {
		// The canonical full-key index is durable evidence too: it must resolve
		// to the same validated final-tranche row, never another valid receipt.
		canonical := s.loaded[e.Source.FullReturnKey]
		marker := s.markers[e.Source.FullReturnKey]
		tranche := s.loaded[e.ReturnKey]
		if canonical == nil || tranche == nil || marker.Kind != "provider_return_alias" || marker.Amount != e.Source.Amount || marker.Currency != e.Source.Currency || marker.Operation != dbo4wallet.ProviderReturnOperation || marker.TransactionID != e.ReturnRowID || canonical.TransactionID != e.ReturnRowID || canonical.TransactionID != tranche.TransactionID {
			return ErrProviderWalletEvidence
		}
		original, _, err := loadProviderEvent(ctx, tx, user, e.AliasOf)
		if err != nil {
			return err
		}
		if original == nil || validateStoredProviderEvent(original) != nil || original.Action != dbo4wallet.ProviderWalletBankTranche || original.Key != e.AliasOf || original.AliasOf != "" || original.Amount != e.Amount || original.Clawback != e.Clawback || original.BeforeReturned != e.BeforeReturned || original.AfterReturned != e.AfterReturned || original.ReturnKey != e.ReturnKey || original.CorrectionMoveKey != e.CorrectionMoveKey || original.Status != dbo4wallet.ProviderWalletApplied || original.Source != e.Source || original.ReturnRowID != e.ReturnRowID || original.CorrectionRowID != e.CorrectionRowID || !bytes.Equal(original.Evidence, e.Evidence) {
			return ErrProviderWalletEvidence
		}
	}
	return nil
}
func (s *providerWalletStage) eventMoves(e *dbo4wallet.ProviderWalletEvent) []ProviderWalletMove {
	var out []ProviderWalletMove
	for _, m := range []*ProviderWalletMove{s.outflow, s.absorption, s.loaded[e.ReturnKey], s.loaded[e.CorrectionMoveKey]} {
		if m == nil {
			continue
		}
		id := m.TransactionID
		if id == e.OutflowRowID || id == e.AbsorptionRowID || id == e.ReturnRowID || id == e.CorrectionRowID {
			out = append(out, *providerMove(m.IdempotencyKey, id, &m.Data))
		}
	}
	return out
}

func (s *providerWalletStage) applyPlan(req ProviderWalletRequest, plan ProviderWalletPlan, params *dal4userus.UserWorkerParams) (ProviderWalletOutcome, error) {
	if s.event != nil && s.event.Status == dbo4wallet.ProviderWalletApplied {
		if plan.ReturnAmount != s.event.Amount || plan.ClawbackAmount != s.event.Clawback || !bytes.Equal(plan.Evidence, s.event.Evidence) {
			return ProviderWalletOutcome{}, ErrProviderWalletConflict
		}
		return cloneProviderOutcome(ProviderWalletOutcome{Event: *s.event, State: s.state, Moves: s.eventMoves(s.event), Replayed: true}), nil
	}
	event := dbo4wallet.ProviderWalletEvent{Source: req.Source, Action: req.Action, Key: req.EventKey, TargetReturned: req.TargetReturned, Status: dbo4wallet.ProviderWalletApplied, CreatedAt: params.Started, AppliedAt: params.Started, Evidence: bytes.Clone(plan.Evidence), BeforeReturned: s.state.Returned, AfterReturned: s.state.Returned}
	if s.event != nil {
		event.CreatedAt = s.event.CreatedAt
		event.DeferredEvidence = bytes.Clone(s.event.Evidence)
	}
	if req.Action == dbo4wallet.ProviderWalletFullReturn && s.outflow == nil {
		if plan.ReturnAmount != 0 || plan.ClawbackAmount != 0 {
			return ProviderWalletOutcome{}, ErrProviderWalletOutflowMissing
		}
		if s.event != nil {
			if !bytes.Equal(plan.Evidence, s.event.Evidence) {
				return ProviderWalletOutcome{}, ErrProviderWalletConflict
			}
			return cloneProviderOutcome(ProviderWalletOutcome{Event: *s.event, State: s.state, Deferred: true, Replayed: true}), nil
		}
		event.Status = dbo4wallet.ProviderWalletDeferred
		event.AppliedAt = time.Time{}
		s.state.PendingFullReturnKey = req.EventKey
		s.queueEvent(s.eventRecord, &event)
		s.queueState()
		return cloneProviderOutcome(ProviderWalletOutcome{Event: event, State: s.state, Deferred: true}), nil
	}
	var moves []ProviderWalletMove
	if req.Action == dbo4wallet.ProviderWalletOutflow {
		event.OutflowRowID = s.outflow.TransactionID
		if s.loaded[req.Source.OutflowKey] == nil {
			s.queueMove(s.outflow, func() string {
				if isRequestedWithdrawalOperation(req.Source.OutflowOperation) {
					return "withdraw"
				}
				return "provider_outflow"
			}(), params)
			moves = append(moves, *s.outflow)
		} else {
			moves = append(moves, *s.outflow)
		}
	}
	if req.Action == dbo4wallet.ProviderWalletAbsorption {
		if plan.ReturnAmount != 0 || plan.ClawbackAmount != 0 {
			return ProviderWalletOutcome{}, ErrProviderWalletConflict
		}
		next, err := checkNextSeq(s.item.Seq)
		if err != nil {
			return ProviderWalletOutcome{}, err
		}
		item, dbo, _, err := calculateWalletMove(WalletMoveRequest{Currency: req.Source.Currency, Amount: req.Source.Amount, Operation: dbo4wallet.OpCmCredit, Ref: strings.TrimPrefix(req.EventKey, "cm:")}, moveCredit, s.spec, s.scoped, s.item, next)
		if err != nil {
			return ProviderWalletOutcome{}, err
		}
		dbo.CreatedAt = params.Started
		dbo.RelatedTransactionID = s.outflow.TransactionID
		m := providerMove(req.EventKey, req.EventKey, dbo)
		s.queueMove(m, "credit", params)
		s.absorption = m
		s.item = item
		s.state.AbsorptionKey = req.EventKey
		event.AbsorptionRowID = m.TransactionID
		moves = append(moves, *m)
	} else {
		active := req
		var returnRecord providerRecord
		if req.Action == dbo4wallet.ProviderWalletOutflow {
			if s.pending == nil {
				if plan.ReturnAmount != 0 || plan.ClawbackAmount != 0 {
					return ProviderWalletOutcome{}, ErrProviderWalletConflict
				}
			} else {
				active.Action = dbo4wallet.ProviderWalletFullReturn
				active.EventKey = req.Source.FullReturnKey
				active.TargetReturned = req.Source.Amount
				returnRecord = s.pendingRecord
			}
		}
		if req.Action != dbo4wallet.ProviderWalletOutflow || s.pending != nil {
			gross, correction, err := s.stageReturn(active, plan, params)
			if err != nil {
				return ProviderWalletOutcome{}, err
			}
			event.ReturnKey = gross.IdempotencyKey
			event.ReturnRowID = gross.TransactionID
			event.Amount = plan.ReturnAmount
			event.Clawback = plan.ClawbackAmount
			event.AfterReturned = s.state.Returned
			moves = append(moves, *gross)
			if correction != nil {
				event.CorrectionMoveKey = correction.IdempotencyKey
				event.CorrectionRowID = correction.TransactionID
				moves = append(moves, *correction)
			}
			if s.pending != nil {
				if req.Action == dbo4wallet.ProviderWalletOutflow {
					applied := event
					applied.Action = dbo4wallet.ProviderWalletFullReturn
					applied.Key = active.EventKey
					applied.TargetReturned = active.TargetReturned
					applied.OutflowRowID = ""
					applied.CreatedAt = s.pending.CreatedAt
					applied.DeferredEvidence = bytes.Clone(s.pending.Evidence)
					s.queueEvent(returnRecord, &applied)
				}
				s.state.PendingFullReturnKey = ""
			}
			if active.Action == dbo4wallet.ProviderWalletBankTranche && s.state.Returned == req.Source.Amount {
				if s.fullEvent != nil || s.loaded[req.Source.FullReturnKey] != nil {
					return ProviderWalletOutcome{}, ErrProviderWalletConflict
				}
				alias := event
				alias.Action = dbo4wallet.ProviderWalletFullReturn
				alias.Key = req.Source.FullReturnKey
				alias.AliasOf = active.EventKey
				s.queueEvent(s.fullRecord, &alias)
				s.queueIndex(req.Source.FullReturnKey, gross.TransactionID, "provider_return_alias", dbo4wallet.ProviderReturnOperation, req.Source.Currency, req.Source.Amount, params)
			}
		}
	}
	s.queueEvent(s.eventRecord, &event)
	s.queueState()
	if s.item != s.before {
		if params.User.Data.Wallet == nil {
			params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem)
		}
		params.User.Data.Wallet[req.Source.Currency] = s.item
		params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Source.Currency}, s.item))
		params.User.Record.MarkAsChanged()
	}
	return cloneProviderOutcome(ProviderWalletOutcome{Event: event, State: s.state, Moves: moves}), nil
}

func (s *providerWalletStage) stageReturn(req ProviderWalletRequest, plan ProviderWalletPlan, params *dal4userus.UserWorkerParams) (*ProviderWalletMove, *ProviderWalletMove, error) {
	source := req.Source
	if s.outflow == nil {
		return nil, nil, ErrProviderWalletOutflowMissing
	}
	if plan.ReturnAmount <= 0 || plan.ReturnAmount > source.Amount-s.state.Returned || req.TargetReturned-s.state.Returned != plan.ReturnAmount {
		return nil, nil, ErrProviderWalletConflict
	}
	if req.Action == dbo4wallet.ProviderWalletFullReturn && s.state.Returned != 0 {
		return nil, nil, ErrProviderWalletConflict
	}
	key := providerCorrectionKey(req)
	if s.loaded[req.EventKey] != nil || s.loaded[key] != nil {
		return nil, nil, ErrProviderWalletEvidence
	}
	if s.item.Balance > math.MaxInt-plan.ReturnAmount || s.item.CashIn > math.MaxInt-plan.ReturnAmount {
		return nil, nil, fmt.Errorf("%w: provider inflow overflow", ErrProviderWalletConflict)
	}
	next, err := checkNextSeq(s.item.Seq)
	if err != nil {
		return nil, nil, err
	}
	recovered := 0
	if s.item.Balance < 0 {
		recovered = -s.item.Balance
		if plan.ReturnAmount < recovered {
			recovered = plan.ReturnAmount
		}
	}
	s.item.Balance += plan.ReturnAmount
	s.item.CashIn += plan.ReturnAmount
	applyWalletItemBounds(&s.item, source.Currency, s.spec.MaxOverdraft, next)
	grossDbo := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Operation: dbo4wallet.ProviderReturnOperation, Currency: source.Currency, Amount: plan.ReturnAmount, Balance: s.item.Balance, Scope: dbo4wallet.ScopeProduct(source.Currency), Ref: req.EventKey, Seq: s.item.Seq, Recovered: recovered, Reverses: source.OutflowKey, Result: dbo4wallet.NewWalletMoveResult(s.item, 0, recovered)}
	grossDbo.CreatedAt = params.Started
	gross := providerMove(req.EventKey, req.EventKey, grossDbo)
	if plan.ClawbackAmount < 0 || plan.ClawbackAmount > plan.ReturnAmount {
		return nil, nil, ErrProviderWalletConflict
	}
	if plan.ClawbackAmount > 0 && (s.absorption == nil || plan.ClawbackAmount > s.absorption.Data.Amount-s.state.Returned || plan.ClawbackAmount > s.item.Available()) {
		return nil, nil, ErrProviderWalletConflict
	}
	var correction *ProviderWalletMove
	if plan.ClawbackAmount > 0 {
		next, err = checkNextSeq(s.item.Seq)
		if err != nil {
			return nil, nil, err
		}
		s.item.Balance -= plan.ClawbackAmount
		applyWalletItemBounds(&s.item, source.Currency, s.spec.MaxOverdraft, next)
		d := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeDebit, Operation: dbo4wallet.ProviderReturnCorrectionOperation, Currency: source.Currency, Amount: -plan.ClawbackAmount, Balance: s.item.Balance, Scope: dbo4wallet.ScopeProduct(source.Currency), Ref: "correction:" + s.absorption.Data.Ref + ":" + req.EventKey, Seq: s.item.Seq, Reverses: s.absorption.IdempotencyKey, Result: dbo4wallet.NewWalletMoveResult(s.item, 0, 0)}
		d.CreatedAt = params.Started
		correction = providerMove(key, key, d)
	}
	s.queueMove(gross, "provider_return", params)
	if correction != nil {
		s.queueMove(correction, "provider_return_correction", params)
	}
	s.state.Returned += plan.ReturnAmount
	s.state.ClawedBack += plan.ClawbackAmount
	return gross, correction, nil
}

func (s *providerWalletStage) queueMove(m *ProviderWalletMove, kind string, p *dal4userus.UserWorkerParams) {
	d := providerMove(m.IdempotencyKey, m.TransactionID, &m.Data).Data
	entry := dal4wallet.NewTransactionEntry(p.User.ID, m.TransactionID, &d)
	s.writes = append(s.writes, providerWrite{entry.Record, true})
	amount := d.Amount
	if amount < 0 {
		amount = -amount
	}
	s.queueIndex(m.IdempotencyKey, m.TransactionID, kind, d.Operation, d.Currency, amount, p)
}
func (s *providerWalletStage) queueIndex(key, txID, kind, operation, currency string, amount int, p *dal4userus.UserWorkerParams) {
	d := &walletMoveIdempotencyDbo{Kind: kind, Operation: operation, Currency: currency, Amount: amount, TransactionID: txID}
	d.CreatedAt = p.Started
	s.writes = append(s.writes, providerWrite{record.NewRecordWithData(newWalletIdempotencyKey(p.User.ID, key), d), true})
}
func (s *providerWalletStage) queueEvent(r providerRecord, e *dbo4wallet.ProviderWalletEvent) {
	s.writes = append(s.writes, providerWrite{record.NewRecordWithData(r.record.Key(), cloneProviderEvent(e)), !r.exists})
}
func (s *providerWalletStage) queueState() {
	v := s.state
	s.writes = append(s.writes, providerWrite{record.NewRecordWithData(s.stateRecord.record.Key(), &v), !s.stateRecord.exists})
}
func (s *providerWalletStage) write(ctx context.Context, tx dal.ReadwriteTransaction) error {
	for _, w := range s.writes {
		var err error
		if w.insert {
			err = tx.Insert(ctx, w.record)
		} else {
			err = tx.Set(ctx, w.record)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
