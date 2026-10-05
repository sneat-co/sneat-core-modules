// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
)

// questionTxAttempts bounds how often the data store retries an admission that lost
// a race with others. Past it the call is told to retry shortly: it is never served
// uncounted.
const questionTxAttempts = 5

// QuestionStore is the aicloud.QuestionStore over the data store.
//
// A question is counted in one transaction that reads the question's record, the
// account's count (at the key the host names), the person's day record and the record of
// the person's first month, then writes the first three, and the fourth when it is not
// there yet (and the meter enforces). Later calls of the same question read and write only
// the question's record, so a pooled count is written once per question, not once per
// model call. The records are server-only (see dbo4aicloud).
//
// Build one with NewQuestionStore.
type QuestionStore struct {
	// contended says an error from the data store is a transaction that lost a race with
	// others and ran out of retries. It is nil when the host passed none.
	contended func(error) bool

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

// Admit implements aicloud.QuestionStore.
func (s *QuestionStore) Admit(ctx context.Context, req aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
	var res aicloud.AdmitResult
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res = aicloud.AdmitResult{} // the worker may run again on contention
		q := newQuestionRecord(req.Product, req.UserID, req.Key)
		qd := q.Data().(*dbo4aicloud.QuestionDbo)
		foundQ, err := load(ctx, tx, q, qd)
		if err != nil {
			return err
		}

		if !startsNewQuestion(qd, foundQ, req) && !qd.GivenBack {
			if req.Weight <= qd.Weight {
				addCall(qd, req)
				res = aicloud.AdmitResult{Admitted: true, Generation: qd.Generation}
				return tx.Set(ctx, q)
			}
			return s.increaseQuestionWeight(ctx, tx, q, qd, req, &res)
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
		p := newPersonRecord(req.Product, req.UserID)
		pd := p.Data().(*dbo4aicloud.QuestionPersonDbo)
		foundP, err := load(ctx, tx, p, pd)
		if err != nil {
			return err
		}

		var firstQuestion bool
		if res, firstQuestion = countQuestion(qd, foundQ, cd, dd, pd, foundP, req); !res.Admitted {
			return nil // refused: nothing is written
		}
		writes := []record.Record{q, c, d}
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
		return nil
	})
	if err != nil {
		return aicloud.AdmitResult{}, s.classify(err)
	}
	if res.Admitted && !res.Counted && !res.UsedKnown {
		// A later call did not read the count, and its answer reports it. These reads are
		// outside the transaction, so they can neither contend with the count's writers nor
		// fail the call: without them the answer simply carries no figure.
		s.reportLaterCall(ctx, req, &res)
	}
	return res, nil
}

// increaseQuestionWeight charges only the difference between a question's old weight
// and a heavier model's weight. The question and its original month's count change in
// one transaction. A refusal leaves the original question and count untouched.
func (s *QuestionStore) increaseQuestionWeight(ctx context.Context, tx dal.ReadwriteTransaction, q record.Record, qd *dbo4aicloud.QuestionDbo, req aicloud.AdmitRequest, res *aicloud.AdmitResult) error {
	key := req.CountKey
	if qd.PeriodID != req.PeriodID {
		if req.CountKeyForPeriod == nil {
			return errors.New("aicloud: no count key for the question's original period")
		}
		key = req.CountKeyForPeriod(qd.PeriodID)
		if key == nil {
			return errors.New("aicloud: the question's original count has no key")
		}
	}
	c := record.NewRecordWithData(key, &dbo4aicloud.QuestionCountDbo{})
	cd := c.Data().(*dbo4aicloud.QuestionCountDbo)
	found, err := load(ctx, tx, c, cd)
	if err != nil {
		return err
	}
	if !found || cd.PeriodID != qd.PeriodID {
		return errors.New("aicloud: the question's original count is missing")
	}
	limit := req.Limit
	if req.Free != nil {
		p := newPersonRecord(req.Product, req.UserID)
		pd := p.Data().(*dbo4aicloud.QuestionPersonDbo)
		if _, err = load(ctx, tx, p, pd); err != nil {
			return err
		}
		limit = req.Free.LimitFor(pd.FirstPeriodID, qd.PeriodID)
	}
	delta := req.Weight - qd.Weight
	*res = aicloud.AdmitResult{Generation: qd.Generation, UsedKnown: true, Used: cd.Used, Limit: limit, Capped: cd.Capped}
	if req.Enforce && (cd.Capped || limit <= 0 || cd.Used > limit-delta) {
		res.Refusal = aicloud.ReasonMonthly
		return nil
	}
	addCall(qd, req)
	qd.Weight = req.Weight
	cd.Used += delta
	if cd.ByMember == nil {
		cd.ByMember = map[string]int64{}
	}
	if previous, ok := cd.ByMember[req.UserID]; ok {
		cd.ByMember[req.UserID] = previous + delta
	} else {
		cd.ByMember[req.UserID] = req.Weight
	}
	cd.UpdatedAt = req.Now.UTC()
	if err = errors.Join(qd.Validate(), cd.Validate()); err != nil {
		return err
	}
	if err = tx.Set(ctx, q); err != nil {
		return err
	}
	if err = tx.Set(ctx, c); err != nil {
		return err
	}
	res.Admitted, res.Used = true, cd.Used
	if qd.PeriodID != req.PeriodID {
		// The delta belongs to the question's original month, but the answer's
		// allowance describes the month in which this call was made.
		res.UsedKnown = false
	}
	return nil
}

// reportLaterCall fills in what the answer to a later call of a question says: the
// account's count and the limit that applies.
func (s *QuestionStore) reportLaterCall(ctx context.Context, req aicloud.AdmitRequest, res *aicloud.AdmitResult) {
	count, err := s.Count(ctx, req.CountKey)
	if err != nil {
		return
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
	err := s.run(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		q := newQuestionRecord(req.Product, req.UserID, req.Key)
		qd := q.Data().(*dbo4aicloud.QuestionDbo)
		found, err := load(ctx, tx, q, qd)
		if err != nil {
			return err
		}
		if !found || qd.GivenBack || qd.OpenCalls != 1 || qd.Generation != req.Generation ||
			qd.AccountID != req.AccountID || qd.PeriodID != req.PeriodID {
			return nil // not this call's to give back: another call was admitted, or it is gone
		}
		c := record.NewRecordWithData(req.CountKey, &dbo4aicloud.QuestionCountDbo{})
		cd := c.Data().(*dbo4aicloud.QuestionCountDbo)
		if _, err = load(ctx, tx, c, cd); err != nil {
			return err
		}
		cd.V, cd.PeriodID = dbo4aicloud.CountVersion, req.PeriodID
		if cd.ResetsAt.IsZero() {
			cd.ResetsAt = req.ResetsAt
		}
		cd.Used = max(cd.Used-qd.Weight, 0)
		cd.Questions = max(cd.Questions-1, 0)
		if left := cd.ByMember[req.UserID] - qd.Weight; left > 0 {
			cd.ByMember[req.UserID] = left
		} else {
			delete(cd.ByMember, req.UserID)
		}
		cd.UpdatedAt = req.Now.UTC()
		qd.GivenBack, qd.OpenCalls, qd.LastAt = true, 0, req.Now.UTC()
		if err = tx.Set(ctx, q); err != nil {
			return err
		}
		return tx.Set(ctx, c)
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
	return record.NewRecordWithData(record.NewKeyWithID(dbo4aicloud.QuestionCollection, id), &dbo4aicloud.QuestionDbo{})
}

func newPersonRecord(product, userID string) record.Record {
	id := dbo4aicloud.PersonDocID(product, userID)
	return record.NewRecordWithData(record.NewKeyWithID(dbo4aicloud.QuestionPersonCollection, id), &dbo4aicloud.QuestionPersonDbo{})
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
	return record.NewRecordWithData(record.NewKeyWithID(dbo4aicloud.QuestionDayCollection, id), &dbo4aicloud.QuestionDayDbo{})
}

// startsNewQuestion says the call is not another call of the question on record: there
// is none, it was paid for by another account, its time or the calls of its kind it may
// have are used up. The call then starts, and counts, a new question under the same key.
// The month is not asked: a question in progress when a month ends was counted in the
// month it began in, and its later calls only add calls.
func startsNewQuestion(q *dbo4aicloud.QuestionDbo, found bool, req aicloud.AdmitRequest) bool {
	switch {
	case !found, q.AccountID != req.AccountID:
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
// (no Enforce) counts and never refuses, and never records a person's first month.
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

	if req.Enforce && !foundP {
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
