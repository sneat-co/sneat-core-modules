// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
)

// questionTxAttempts bounds how often the data store retries an admission that lost
// a race with others. Past it the call is told to retry shortly: it is never served
// uncounted.
const questionTxAttempts = 5

// Firestore timestamps round down to microseconds. Use that same UTC instant
// for period/day selection, admission records, and immutable call-ID replay.
func admissionTime(now time.Time) time.Time {
	return now.UTC().Truncate(time.Microsecond)
}

// QuestionStore is the aicloud.QuestionStore over the data store.
//
// A question is counted in one transaction that reads the question's record, the
// account's count (at the key the host names), the person's day record and the record of
// the person's first month, then writes those records and an immutable admission
// record. Later calls write the question and their own admission record; only a
// heavier call changes a pooled count, by the positive difference. The records are
// server-only (see dbo4aicloud).
//
// Build one with NewQuestionStore, or opt into current transaction authority with
// NewAuthorizedQuestionStore.
type QuestionStore struct {
	// contended says an error from the data store is a transaction that lost a race with
	// others and ran out of retries. It is nil when the host passed none.
	contended         func(error) bool
	authorityRequired bool
	authority         aicloud.AdmissionAuthority
	authorityNow      func() time.Time

	// run runs a read-write transaction; read reads a record outside one. They are the
	// seams a test puts a serialising or failing backend behind.
	run  func(ctx context.Context, worker dal.RWTxWorker) error
	read func(ctx context.Context, rec record.Record) error
}

var _ aicloud.QuestionStore = (*QuestionStore)(nil)

// NewQuestionStore builds a QuestionStore over the facade's data store.
//
// contended says an error from the data store is a transaction that lost a race with
// others and ran out of retries (for Firestore, gRPC Aborted). The host knows its backend,
// so the host passes it, and passes nil on purpose when it has none: then such an error is
// an ordinary error, the call is still refused and nothing is counted, and only the
// refusal is a 503 rather than a "retry shortly".
func NewQuestionStore(contended func(error) bool) *QuestionStore {
	return &QuestionStore{contended: contended, run: runQuestionTx, read: readRecord}
}

func runQuestionTx(ctx context.Context, worker dal.RWTxWorker) error {
	return facade.RunReadwriteTransaction(ctx, worker, dal.TxWithAttempts(questionTxAttempts))
}

func readRecord(ctx context.Context, rec record.Record) error {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.Get(ctx, rec)
}

// ContextChanged checks a live generation before model and quota refusals. The
// transactional check in Admit remains authoritative if another call races it.
func (s *QuestionStore) ContextChanged(ctx context.Context, req aicloud.AdmitRequest) (bool, error) {
	req.Now = admissionTime(req.Now)
	q := newQuestionRecord(req.Product, req.UserID, req.Key)
	qd := q.Data().(*dbo4aicloud.QuestionDbo)
	err := s.read(ctx, q)
	if record.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = qd.Validate(); err != nil {
		return false, err
	}
	return !startsNewQuestion(qd, true, req) && (qd.AccountID != req.AccountID || qd.Product != req.Product), nil
}

// Admit implements aicloud.QuestionStore.
func (s *QuestionStore) Admit(ctx context.Context, req aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
	if err := s.validateAuthorityRequest(req); err != nil {
		return aicloud.AdmitResult{}, err
	}
	req.Now = admissionTime(req.Now)
	if err := snapshotPreparedRequest(&req); err != nil {
		return aicloud.AdmitResult{}, err
	}
	if req.PeriodID != aicloud.PeriodID(req.Now) || !req.ResetsAt.Equal(aicloud.PeriodResetsAt(req.Now)) {
		return aicloud.AdmitResult{}, errors.New("aicloud: admission period does not match UTC call time")
	}
	if err := validatePaidRequest(req); err != nil {
		return aicloud.AdmitResult{}, paidRefusalError(err)
	}
	if err := validateFreeRequest(req); err != nil {
		return aicloud.AdmitResult{}, err
	}
	if req.CallID == "" {
		req.CallID = uuid.NewString()
	}
	var res aicloud.AdmitResult
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res = aicloud.AdmitResult{} // the worker may run again on contention
		if err := s.authorizeAdmission(ctx, tx, req); err != nil {
			return err
		}
		callRec := newCallRecord(req.CallID)
		oldCall := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
		if found, err := load(ctx, tx, callRec, oldCall); err != nil {
			return err
		} else if found {
			if oldCall.GivenBack {
				return errors.New("aicloud: a released call ID cannot be readmitted")
			}
			if oldCall.Product != req.Product || oldCall.UserID != req.UserID || oldCall.AccountID != req.AccountID || oldCall.AdmissionPeriodID != req.PeriodID || oldCall.QuestionID != dbo4aicloud.QuestionDocID(req.Product, req.UserID, req.Key) {
				return errors.New("aicloud: call ID belongs to another admission")
			}
			same, err := sameAdmissionIntent(oldCall, req)
			if err != nil {
				return err
			}
			if !same {
				return errors.New("aicloud: call ID has a different admission intent")
			}
			q := newQuestionRecord(req.Product, req.UserID, req.Key)
			qd := q.Data().(*dbo4aicloud.QuestionDbo)
			foundQ, err := load(ctx, tx, q, qd)
			if err != nil {
				return err
			}
			if !foundQ || qd.Generation != oldCall.Generation || oldCall.GenerationID != fmt.Sprintf("%s:%d", oldCall.QuestionID, qd.Generation) {
				return errors.New("aicloud: call ID belongs to an earlier question generation")
			}
			res = aicloud.AdmitResult{Admitted: true, Replayed: true, CallID: oldCall.CallID, GenerationID: oldCall.GenerationID, Generation: oldCall.Generation, AdmissionPeriodID: oldCall.AdmissionPeriodID, Counted: oldCall.QuestionAdded}
			return nil
		}
		q := newQuestionRecord(req.Product, req.UserID, req.Key)
		qd := q.Data().(*dbo4aicloud.QuestionDbo)
		foundQ, err := load(ctx, tx, q, qd)
		if err != nil {
			return err
		}
		if !startsNewQuestion(qd, foundQ, req) && !qd.GivenBack && (qd.AccountID != req.AccountID || qd.Product != req.Product) {
			res.Refusal = aicloud.ReasonQuestionContextChanged
			return nil
		}
		paid, err := loadPaidAdmission(ctx, tx, req)
		if err != nil {
			return paidRefusalError(err)
		}
		var personRec record.Record
		var person *dbo4aicloud.QuestionPersonDbo
		var foundPerson bool
		if req.RequireMoney {
			personRec = newPersonRecord(req.Product, req.UserID)
			person = personRec.Data().(*dbo4aicloud.QuestionPersonDbo)
			foundPerson, err = load(ctx, tx, personRec, person)
			if err != nil {
				return err
			}
			if foundPerson && (person.Product != req.Product || person.UserID != req.UserID ||
				person.FirstPeriodID != aicloud.PeriodID(person.FirstAt) || person.FirstAt.After(req.Now)) {
				return aicloud.ErrFreeMoneyUnresolved
			}
		}
		firstPeriod := ""
		if person != nil {
			firstPeriod = person.FirstPeriodID
		}
		free, err := loadFreeAdmission(ctx, tx, req, firstPeriod)
		if err != nil {
			return err
		}

		if !startsNewQuestion(qd, foundQ, req) && !qd.GivenBack {
			if req.Weight <= qd.Weight {
				if !paidRoom(req, paid, &res) || !freeRoom(req, free, &res) {
					return nil
				}
				if err := s.markFirstCallHasLater(ctx, tx, qd); err != nil {
					return err
				}
				if err := markGuardedFirstPeriod(ctx, tx, req, personRec, person, foundPerson); err != nil {
					return err
				}
				addCall(qd, req)
				res = aicloud.AdmitResult{Admitted: true, Generation: qd.Generation}
				if err := s.writeAdmission(ctx, tx, q, req, &res, 0, false, free); err != nil {
					return err
				}
				return reserveMoney(ctx, tx, req, paid, free)
			}
			return s.increaseQuestionWeight(ctx, tx, q, qd, req, paid, free, personRec, person, foundPerson, &res)
		}

		// All reads before all writes: the count and the day are read now, then the
		// three records are written.
		c := record.NewRecordWithData(req.CountKey, &dbo4aicloud.QuestionCountDbo{})
		cd := c.Data().(*dbo4aicloud.QuestionCountDbo)
		if _, err = load(ctx, tx, c, cd); err != nil {
			return err
		}
		d := newDayRecord(req.Product, req.UserID, dayKey(req.Now))
		dd := d.Data().(*dbo4aicloud.QuestionDayDbo)
		if _, err = load(ctx, tx, d, dd); err != nil {
			return err
		}
		p, pd, foundP := personRec, person, foundPerson
		if p == nil {
			p = newPersonRecord(req.Product, req.UserID)
			pd = p.Data().(*dbo4aicloud.QuestionPersonDbo)
			foundP, err = load(ctx, tx, p, pd)
			if err != nil {
				return err
			}
		}

		var firstQuestion bool
		if res, firstQuestion = countQuestion(qd, foundQ, cd, dd, pd, foundP, req); !res.Admitted {
			return nil // refused: nothing is written
		}
		if !paidRoom(req, paid, &res) || !freeRoom(req, free, &res) {
			return nil
		}
		qd.FirstCallID = req.CallID
		call, err := admissionCall(req, q, qd.Generation, req.CountKey, d.Key(), req.Weight, true, free)
		if err != nil {
			return err
		}
		res.CallID, res.GenerationID, res.AdmissionPeriodID = call.CallID, call.GenerationID, call.AdmissionPeriodID
		callRec = record.NewRecordWithData(callRec.Key(), call)
		writes := []record.Record{q, c, d, callRec}
		if firstQuestion {
			writes = append(writes, p)
		}
		if err = errors.Join(qd.Validate(), cd.Validate(), dd.Validate(), validateIf(firstQuestion, pd)); err != nil {
			return err
		}
		for _, rec := range writes {
			if err = tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return reserveMoney(ctx, tx, req, paid, free)
	})
	if err != nil {
		return aicloud.AdmitResult{}, s.classify(err)
	}
	if req.RequireMoney && res.Admitted {
		res.MoneyReserved = true // the transaction committed the call and counter together
	}
	if res.Admitted && !res.UsedKnown {
		// A later call or an idempotent replay did not read the count, and its answer
		// reports the current figure. These reads are
		// outside the transaction, so they can neither contend with the count's writers nor
		// fail the call: without them the answer simply carries no figure.
		s.reportLaterCall(ctx, req, &res)
	}
	return res, nil
}

// increaseQuestionWeight charges only the difference between a question's old weight
// and a heavier model's weight. The difference belongs to this call's UTC
// admission month. A refusal leaves both the question and count untouched.
func (s *QuestionStore) increaseQuestionWeight(ctx context.Context, tx dal.ReadwriteTransaction, q record.Record, qd *dbo4aicloud.QuestionDbo, req aicloud.AdmitRequest, paid *paidAdmission, free *freeAdmission, personRec record.Record, person *dbo4aicloud.QuestionPersonDbo, foundPerson bool, res *aicloud.AdmitResult) error {
	c := record.NewRecordWithData(req.CountKey, &dbo4aicloud.QuestionCountDbo{})
	cd := c.Data().(*dbo4aicloud.QuestionCountDbo)
	found, err := load(ctx, tx, c, cd)
	if err != nil {
		return err
	}
	if found && cd.PeriodID != req.PeriodID {
		return errors.New("aicloud: the admission count has another period")
	}
	limit := req.Limit
	if req.Free != nil {
		p := newPersonRecord(req.Product, req.UserID)
		pd := p.Data().(*dbo4aicloud.QuestionPersonDbo)
		if _, err = load(ctx, tx, p, pd); err != nil {
			return err
		}
		limit = req.Free.LimitFor(pd.FirstPeriodID, req.PeriodID)
	}
	delta := req.Weight - qd.Weight
	*res = aicloud.AdmitResult{Generation: qd.Generation, UsedKnown: true, Used: cd.Used, Limit: limit, Capped: cd.Capped}
	if req.Enforce && (cd.Capped || limit <= 0 || cd.Used > limit-delta) {
		res.Refusal = aicloud.ReasonMonthly
		return nil
	}
	if !paidRoom(req, paid, res) || !freeRoom(req, free, res) {
		return nil
	}
	if err = s.markFirstCallHasLater(ctx, tx, qd); err != nil {
		return err
	}
	if err := markGuardedFirstPeriod(ctx, tx, req, personRec, person, foundPerson); err != nil {
		return err
	}
	addCall(qd, req)
	qd.Weight = req.Weight
	cd.V, cd.PeriodID, cd.ResetsAt = dbo4aicloud.CountVersion, req.PeriodID, req.ResetsAt.UTC()
	cd.Used += delta
	if cd.ByMember == nil {
		cd.ByMember = map[string]int64{}
	}
	if _, foundMember := cd.ByMember[req.UserID]; !foundMember && cd.Questions > 0 && qd.PeriodID == req.PeriodID {
		// Older valid counters may predate per-member attribution. The live
		// question's already admitted weight is known in this same period.
		cd.ByMember[req.UserID] = req.Weight
	} else {
		cd.ByMember[req.UserID] += delta
	}
	cd.UpdatedAt = req.Now.UTC()
	if err = errors.Join(qd.Validate(), cd.Validate()); err != nil {
		return err
	}
	if err = tx.Set(ctx, c); err != nil {
		return err
	}
	if err = s.writeAdmission(ctx, tx, q, req, res, delta, false, free); err != nil {
		return err
	}
	if err = reserveMoney(ctx, tx, req, paid, free); err != nil {
		return err
	}
	res.Admitted, res.Used = true, cd.Used
	return nil
}

func (s *QuestionStore) markFirstCallHasLater(ctx context.Context, tx dal.ReadwriteTransaction, q *dbo4aicloud.QuestionDbo) error {
	if q.FirstCallID == "" {
		return nil
	} // historical record before per-call admissions
	first := newCallRecord(q.FirstCallID)
	data := first.Data().(*dbo4aicloud.QuestionCallDbo)
	found, err := load(ctx, tx, first, data)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("aicloud: first admission record is missing")
	}
	if data.HasLaterCall {
		return nil
	}
	data.HasLaterCall = true
	return tx.Set(ctx, first)
}

func (s *QuestionStore) writeAdmission(ctx context.Context, tx dal.ReadwriteTransaction, q record.Record, req aicloud.AdmitRequest, res *aicloud.AdmitResult, weight int64, first bool, free *freeAdmission) error {
	call, err := admissionCall(req, q, q.Data().(*dbo4aicloud.QuestionDbo).Generation, req.CountKey,
		newDayRecord(req.Product, req.UserID, dayKey(req.Now)).Key(), weight, first, free)
	if err != nil {
		return err
	}
	if err = tx.Set(ctx, q); err != nil {
		return err
	}
	if err = tx.Set(ctx, record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCallCollection, req.CallID), call)); err != nil {
		return err
	}
	res.CallID, res.GenerationID, res.AdmissionPeriodID = call.CallID, call.GenerationID, call.AdmissionPeriodID
	return nil
}

// reportLaterCall fills in what the answer to a later call of a question says: the
// account's count and the limit that applies.
func (s *QuestionStore) reportLaterCall(ctx context.Context, req aicloud.AdmitRequest, res *aicloud.AdmitResult) {
	count, err := s.Count(ctx, req.CountKey)
	if err != nil {
		return
	}
	if res.Counted { // an idempotent replay of the first call
		day := newDayRecord(req.Product, req.UserID, dayKey(req.Now))
		dd := day.Data().(*dbo4aicloud.QuestionDayDbo)
		if err := s.read(ctx, day); err == nil && dd.Validate() == nil {
			res.DayUsed = dd.Questions
		}
	}
	limit := req.Limit
	if req.Free != nil {
		first, err := s.FirstPeriod(ctx, req.Product, req.UserID)
		if err != nil {
			return
		}
		limit = req.Free.LimitFor(first, req.PeriodID)
	}
	res.Used, res.Capped, res.Limit, res.UsedKnown = count.Used, count.Capped, limit, true
}

// GiveBack implements aicloud.QuestionStore.
func (s *QuestionStore) GiveBack(ctx context.Context, req aicloud.GiveBackRequest) error {
	if req.CallID == "" {
		return nil
	}
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		callRec := newCallRecord(req.CallID)
		call := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
		foundCall, err := load(ctx, tx, callRec, call)
		if err != nil {
			return err
		}
		if !foundCall || call.GivenBack || !call.QuestionAdded || call.HasLaterCall {
			return nil
		}
		if call.Product != req.Product || call.UserID != req.UserID || call.AccountID != req.AccountID ||
			call.AdmissionPeriodID != req.PeriodID || call.GenerationID != fmt.Sprintf("%s:%d", call.QuestionID, req.Generation) {
			return nil
		}
		q := newQuestionRecord(req.Product, req.UserID, req.Key)
		qd := q.Data().(*dbo4aicloud.QuestionDbo)
		found, err := load(ctx, tx, q, qd)
		if err != nil {
			return err
		}
		if !found || fmt.Sprint(q.Key().ID) != call.QuestionID {
			return nil
		}
		countKey := keyFromPath(call.CountCounter)
		c := record.NewRecordWithData(countKey, &dbo4aicloud.QuestionCountDbo{})
		cd := c.Data().(*dbo4aicloud.QuestionCountDbo)
		foundCount, err := load(ctx, tx, c, cd)
		if err != nil {
			return err
		}
		if !foundCount || cd.PeriodID != call.AdmissionPeriodID || cd.Used < call.WeightAdded || cd.Questions < 1 || cd.ByMember[call.UserID] < call.WeightAdded {
			return errors.New("aicloud: admission counter cannot be safely released")
		}
		cd.Used -= call.WeightAdded
		cd.Questions--
		if left := cd.ByMember[call.UserID] - call.WeightAdded; left > 0 {
			cd.ByMember[call.UserID] = left
		} else {
			delete(cd.ByMember, call.UserID)
		}
		cd.UpdatedAt = req.Now.UTC()
		call.GivenBack = true
		if qd.Generation == req.Generation {
			qd.GivenBack, qd.OpenCalls, qd.LastAt = true, 0, req.Now.UTC()
			if err = tx.Set(ctx, q); err != nil {
				return err
			}
		}
		if err = tx.Set(ctx, c); err != nil {
			return err
		}
		return tx.Set(ctx, callRec)
	})
	return s.classify(err)
}

// Count implements aicloud.QuestionStore.
func (s *QuestionStore) Count(ctx context.Context, key *record.Key) (aicloud.QuestionCount, error) {
	rec := record.NewRecordWithData(key, &dbo4aicloud.QuestionCountDbo{})
	cd := rec.Data().(*dbo4aicloud.QuestionCountDbo)
	err := s.read(ctx, rec)
	if record.IsNotFound(err) {
		return aicloud.QuestionCount{}, nil
	}
	if err != nil {
		return aicloud.QuestionCount{}, err
	}
	if err = cd.Validate(); err != nil {
		return aicloud.QuestionCount{}, err
	}
	return aicloud.QuestionCount{Used: cd.Used, Questions: cd.Questions, Capped: cd.Capped}, nil
}

// FirstPeriod implements aicloud.QuestionStore.
func (s *QuestionStore) FirstPeriod(ctx context.Context, product, userID string) (string, error) {
	p := newPersonRecord(product, userID)
	pd := p.Data().(*dbo4aicloud.QuestionPersonDbo)
	err := s.read(ctx, p)
	if record.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err = pd.Validate(); err != nil {
		return "", err
	}
	return pd.FirstPeriodID, nil
}

// classify marks an error that is a lost race, so that it is answered "retry
// shortly".
func (s *QuestionStore) classify(err error) error {
	if err != nil && !errors.Is(err, aicloud.ErrContended) && s.contended != nil && s.contended(err) {
		return fmt.Errorf("%w: %v", aicloud.ErrContended, err)
	}
	return err
}

// validator is the persisted shape of a record this file reads.
type validator interface{ Validate() error }

// getter reads a record: a transaction does, and so does the database.
type getter interface {
	Get(ctx context.Context, rec record.Record) error
}

// load reads a record in the transaction. A record that was never written is not an
// error (found is false and the data stays zero); one that is there but cannot be
// trusted is, so that a damaged record fails the call instead of being counted from.
func load(ctx context.Context, tx getter, rec record.Record, data validator) (found bool, err error) {
	if err = tx.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, data.Validate()
}

func newQuestionRecord(product, userID, key string) record.Record {
	id := dbo4aicloud.QuestionDocID(product, userID, key)
	return record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCollection, id), &dbo4aicloud.QuestionDbo{})
}

func newPersonRecord(product, userID string) record.Record {
	id := dbo4aicloud.PersonDocID(product, userID)
	return record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionPersonCollection, id), &dbo4aicloud.QuestionPersonDbo{})
}

// validateIf validates a record that is about to be written, and only then.
func validateIf(write bool, v validator) error {
	if !write {
		return nil
	}
	return v.Validate()
}

func newDayRecord(product, userID, day string) record.Record {
	id := dbo4aicloud.DocID(product, userID, day)
	return record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionDayCollection, id), &dbo4aicloud.QuestionDayDbo{})
}

// startsNewQuestion says the call is not another call of the question on record: there
// is none, it was given back, its time or the calls of its kind it may
// have are used up. The call then starts, and counts, a new question under the same key.
// The month is not asked: a question in progress when a month ends was counted in the
// month it began in, and its later calls only add calls.
func startsNewQuestion(q *dbo4aicloud.QuestionDbo, found bool, req aicloud.AdmitRequest) bool {
	switch {
	case !found, q.GivenBack:
		return true
	case req.Now.Sub(q.FirstAt) > req.Window:
		return true
	case req.Kind == aicloud.CallChat:
		return q.ChatCalls >= req.MaxChatCalls
	}
	return q.DecisionCalls >= req.MaxDecisionCalls
}

// addCall records one call admitted under the question.
func addCall(q *dbo4aicloud.QuestionDbo, req aicloud.AdmitRequest) {
	if req.Kind == aicloud.CallChat {
		q.ChatCalls++
	} else {
		q.DecisionCalls++
	}
	q.OpenCalls++
	q.LastAt = req.Now.UTC()
}

// countQuestion admits (or refuses) the first call of a question, which counts it. It
// changes q, c and d only when it admits, and p too when it admits the first question of a
// person under enforcing (firstQuestion is then true): the caller writes them. Observing
// (no Enforce) counts without question-limit refusal. A required hard-money
// admission still records the first month on its first guarded call.
//
// The limit is the account's, or for a free person the number of their first month while
// no first month is recorded or the recorded one is this period, and the later number
// after it.
func countQuestion(q *dbo4aicloud.QuestionDbo, foundQ bool, c *dbo4aicloud.QuestionCountDbo, d *dbo4aicloud.QuestionDayDbo, p *dbo4aicloud.QuestionPersonDbo, foundP bool, req aicloud.AdmitRequest) (res aicloud.AdmitResult, firstQuestion bool) {
	limit := req.Limit
	if req.Free != nil {
		limit = req.Free.LimitFor(p.FirstPeriodID, req.PeriodID)
	}
	res = aicloud.AdmitResult{UsedKnown: true, Used: c.Used, Limit: limit, DayUsed: d.Questions, Capped: c.Capped}
	if req.Enforce {
		switch {
		case c.Capped, limit <= 0, c.Used+req.Weight > limit:
			res.Refusal = aicloud.ReasonMonthly
			return res, false
		case req.DailyLimit <= 0, d.Questions >= req.DailyLimit:
			res.Refusal = aicloud.ReasonDaily
			return res, false
		}
	}

	if startsNewQuestion(q, foundQ, req) {
		*q = dbo4aicloud.QuestionDbo{
			V: dbo4aicloud.QuestionVersion, Product: req.Product, UserID: req.UserID,
			Generation: q.Generation + 1, FirstAt: req.Now.UTC(),
		}
	}
	q.AccountID, q.PeriodID, q.Weight = req.AccountID, req.PeriodID, req.Weight
	q.GivenBack, q.OpenCalls = false, 0
	addCall(q, req)

	c.V, c.PeriodID, c.ResetsAt, c.UpdatedAt = dbo4aicloud.CountVersion, req.PeriodID, req.ResetsAt.UTC(), req.Now.UTC()
	c.Used += req.Weight
	c.Questions++
	if c.ByMember == nil {
		c.ByMember = map[string]int64{}
	}
	c.ByMember[req.UserID] += req.Weight

	d.Product, d.UserID, d.Day, d.UpdatedAt = req.Product, req.UserID, dayKey(req.Now), req.Now.UTC()
	d.Questions++

	if (req.Enforce || req.RequireMoney) && !foundP {
		*p = dbo4aicloud.QuestionPersonDbo{
			V: dbo4aicloud.PersonVersion, Product: req.Product, UserID: req.UserID,
			FirstPeriodID: req.PeriodID, FirstAt: req.Now.UTC(),
		}
		firstQuestion = true
	}

	res.Admitted, res.Counted, res.Generation = true, true, q.Generation
	res.Used, res.DayUsed = c.Used, d.Questions
	return res, firstQuestion
}
