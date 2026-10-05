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
// account's count (at the key the host names) and the person's day record, then
// writes all three. Later calls of the same question read and write only the
// question's record, so a pooled count is written once per question, not once per
// model call. The three records are server-only (see dbo4aicloud).
//
// Build one with NewQuestionStore.
type QuestionStore struct {
	// Contended says an error from the data store is a transaction that lost a race with
	// others and ran out of retries (for Firestore, gRPC Aborted). The host knows its
	// backend, so the host sets it. Unset, such an error is an ordinary error: the call
	// is still refused and nothing is counted, only the refusal is a 503 rather than a
	// "retry shortly".
	Contended func(error) bool

	// run runs a read-write transaction; read reads a record outside one. They are the
	// seams a test puts a serialising or failing backend behind.
	run  func(ctx context.Context, worker dal.RWTxWorker) error
	read func(ctx context.Context, rec record.Record) error
}

var _ aicloud.QuestionStore = (*QuestionStore)(nil)

// NewQuestionStore builds a QuestionStore over the facade's data store.
func NewQuestionStore() *QuestionStore {
	return &QuestionStore{run: runQuestionTx, read: readRecord}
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
			addCall(qd, req)
			res = aicloud.AdmitResult{Admitted: true, Generation: qd.Generation}
			return tx.Set(ctx, q)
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

		if res = countQuestion(qd, foundQ, cd, dd, req); !res.Admitted {
			return nil // refused: nothing is written
		}
		if err = errors.Join(qd.Validate(), cd.Validate(), dd.Validate()); err != nil {
			return err
		}
		for _, rec := range []record.Record{q, c, d} {
			if err = tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return aicloud.AdmitResult{}, s.classify(err)
	}
	if res.Admitted && !res.Counted {
		// A later call did not read the count, and its answer reports it. This read is
		// outside the transaction, so it can neither contend with the count's writers nor
		// fail the call: without it the answer simply carries no figure.
		if count, err := s.Count(ctx, req.CountKey); err == nil {
			res.Used, res.Capped, res.UsedKnown = count.Used, count.Capped, true
		}
	}
	return res, nil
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

// classify marks an error that is a lost race, so that it is answered "retry
// shortly".
func (s *QuestionStore) classify(err error) error {
	if err != nil && !errors.Is(err, aicloud.ErrContended) && s.Contended != nil && s.Contended(err) {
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

func newDayRecord(product, userID, day string) record.Record {
	id := dbo4aicloud.DocID(product, userID, day)
	return record.NewRecordWithData(record.NewKeyWithID(dbo4aicloud.QuestionDayCollection, id), &dbo4aicloud.QuestionDayDbo{})
}

// startsNewQuestion says the call is not another call of the question on record: there
// is none, it was paid for by another account or in another month, its time or the
// calls of its kind it may have are used up. The call then starts, and counts, a new
// question under the same key.
func startsNewQuestion(q *dbo4aicloud.QuestionDbo, found bool, req aicloud.AdmitRequest) bool {
	switch {
	case !found, q.AccountID != req.AccountID, q.PeriodID != req.PeriodID:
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
// changes q, c and d only when it admits; the caller writes them. Observing (no
// Enforce) counts and never refuses.
func countQuestion(q *dbo4aicloud.QuestionDbo, foundQ bool, c *dbo4aicloud.QuestionCountDbo, d *dbo4aicloud.QuestionDayDbo, req aicloud.AdmitRequest) aicloud.AdmitResult {
	res := aicloud.AdmitResult{UsedKnown: true, Used: c.Used, DayUsed: d.Questions, Capped: c.Capped}
	if req.Enforce {
		switch {
		case c.Capped, req.Limit <= 0, c.Used+req.Weight > req.Limit:
			res.Refusal = aicloud.ReasonMonthly
			return res
		case req.DailyLimit <= 0, d.Questions >= req.DailyLimit:
			res.Refusal = aicloud.ReasonDaily
			return res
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

	res.Admitted, res.Counted, res.Generation = true, true, q.Generation
	res.Used, res.DayUsed = c.Used, d.Questions
	return res
}
