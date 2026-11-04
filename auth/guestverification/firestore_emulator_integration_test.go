//go:build integration

// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

type nativeVerificationDB struct {
	dal.DB
	callbacks atomic.Int64
}

func (db *nativeVerificationDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		db.callbacks.Add(1)
		return work(ctx, tx)
	}, options...)
}

// This runs only through the existing owned CI emulator job. It starts no server,
// uses no account/email/phone provider and refuses any non-demo/nonloopback target
// before constructing a client or making the first database operation.
func TestGuestVerificationFirestoreAtomicContactReplay(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("owned CI Firestore emulator target is required")
		}
		t.Skip("owned Firestore emulator environment is required")
	}
	hostname, port, err := net.SplitHostPort(host)
	if err != nil {
		t.Fatal("invalid Firestore emulator address")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 || (hostname != "127.0.0.1" && hostname != "localhost" && hostname != "::1") || project != "demo-core-money" {
		t.Fatal("refusing non-owned Firestore emulator target")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	if err != nil {
		t.Fatal("create emulator client")
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error("close emulator client")
		}
	})
	protected, err := firestorepolicy.ProtectRootCollections(dalgo2firestore.NewDatabase("(default)", client))
	if err != nil {
		t.Fatal(err)
	}
	native := &nativeVerificationDB{DB: protected}
	realm := fmt.Sprintf("emulator_%d", time.Now().UnixNano())
	f := fixtureWithDB(t, ctx, native, realm)
	e := f.bind(t, "native_contact_"+realm, false)
	binding := f.binding(t, e)
	var producer c.Producer = f.service
	consumerKey := consumerContactKey(binding)
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		plan, value, err := a.PrepareCollect(ctx, e, c.Collect{RequestID: reqID("native-collect"), Channel: c.Phone, Contact: "+100900", ExpiresAt: binding.ContactUntil})
		if err != nil {
			return err
		}
		if err = a.Apply(ctx, plan); err != nil {
			return err
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(consumerKey, &consumerContact{Handle: value.Current.Handle, ValueGeneration: value.Current.Generation, Consent: true}))
	})
	if err != nil {
		t.Fatal("native contact/consumer collection commit", err)
	}
	readConsumer := func() consumerContact {
		t.Helper()
		var current consumerContact
		if err := native.Get(ctx, record.NewRecordWithData(consumerKey, &current)); err != nil {
			t.Fatal("read native consumer", err)
		}
		return current
	}
	countProofs := func() int {
		t.Helper()
		docs := client.Collection("ext").Doc("auth").Collection("guestVerificationRealms").Doc(realm).Collection("proofs").Documents(ctx)
		defer docs.Stop()
		count := 0
		for {
			_, err := docs.Next()
			if errors.Is(err, iterator.Done) {
				return count
			}
			if err != nil {
				t.Fatal("count native scoped proofs", err)
			}
			count++
		}
	}
	makeChallenge := func(label string) c.Confirm {
		t.Helper()
		current := readConsumer()
		started, err := producer.Begin(ctx, e, c.Begin{RequestID: reqID(label), Channel: c.Phone, Purpose: c.VerifyContact, ContactHandle: current.Handle, ExpectedContactGeneration: current.Generation})
		if err != nil {
			t.Fatal("begin native verification", err)
		}
		return c.Confirm{RequestID: reqID(label + "-confirm"), Challenge: started.Challenge, Code: f.sender.code("+100900")}
	}
	var observed c.Confirmation
	consume := func(input c.Confirm, expected int64) error {
		return producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
			plan, result, err := a.PrepareConsume(ctx, e, input)
			if err != nil {
				return err
			}
			current := &consumerContact{}
			if err = a.Transaction().Get(ctx, record.NewRecordWithData(consumerKey, current)); err != nil {
				return err
			}
			if result.Replayed {
				if _, err = a.PreparedProof(plan); !errors.Is(err, c.ErrOrder) {
					return errors.New("replayed confirmation exposed relink authority")
				}
				observed = result
				return a.Apply(ctx, plan)
			}
			if current.Generation != expected {
				return c.ErrConflict
			}
			proof, err := a.PreparedProof(plan)
			if err != nil {
				return err
			}
			if proof.ContactHandle != current.Handle || proof.ContactValueGeneration != current.ValueGeneration {
				return c.ErrConflict
			}
			current.Generation++
			current.Attachments++
			current.Proof = proof.ID
			if err = a.Apply(ctx, plan); err != nil {
				return err
			}
			return a.Transaction().Set(ctx, record.NewRecordWithData(consumerKey, current))
		})
	}
	firstInput := makeChallenge("native-first")
	unknown := &faultDB{DB: native, unknown: true}
	unknown.armed.Store(true)
	f.service.db = unknown
	if err = consume(firstInput, 0); err == nil {
		t.Fatal("lost native acknowledgment was not simulated")
	}
	first := readConsumer()
	if first.Generation != 1 || first.Attachments != 1 || first.Proof == "" || countProofs() != 1 {
		t.Fatal("proof/consumer commit was not atomic", first)
	}
	if err = consume(firstInput, 0); err != nil || !observed.Replayed || observed.ProofID != first.Proof || observed.Current.ContactGeneration != 1 {
		t.Fatal("native exact retry did not recover original/current separately", observed, err)
	}
	if current := readConsumer(); current != first || countProofs() != 1 {
		t.Fatal("native replay reapplied proof/linkage", current)
	}
	if err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		proof, err := a.CurrentContactProof(ctx, e, first.Handle, first.Proof)
		if err == nil && (proof.ContactHandle != first.Handle || proof.ID != first.Proof) {
			return errors.New("native current proof linkage differs")
		}
		return err
	}); err != nil {
		t.Fatal("native current proof read", err)
	}
	// Two independent genuine challenges compete for one observed consumer
	// generation. Firestore locking/retries must permit exactly one committed
	// additional proof+linkage; the failed contender leaves no extra proof row.
	left, right := makeChallenge("native-left"), makeChallenge("native-right")
	start := make(chan struct{})
	results := make(chan error, 2)
	callbacksBefore := native.callbacks.Load()
	for _, input := range []c.Confirm{left, right} {
		go func(input c.Confirm) { <-start; results <- consume(input, 1) }(input)
	}
	close(start)
	winners, conflicts := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			winners++
		} else if errors.Is(err, c.ErrConflict) {
			conflicts++
		} else {
			t.Fatal("native contender failed unexpectedly", err)
		}
	}
	current := readConsumer()
	if winners != 1 || conflicts != 1 || current.Generation != 2 || current.Attachments != 2 || current.Proof == first.Proof || countProofs() != 2 {
		t.Fatal("native linkage CAS/rollback failed", winners, conflicts, current)
	}
	if err = consume(firstInput, 0); err != nil || !observed.Replayed {
		t.Fatal("old native semantic retry failed", err)
	}
	if after := readConsumer(); after != current || countProofs() != 2 {
		t.Fatal("old replay overwrote newer native linkage", after)
	}
	t.Logf("native verification atomic replay: first=1 final=2 proofs=2 winners=%d conflicts=%d contender_callbacks=%d", winners, conflicts, native.callbacks.Load()-callbacksBefore)

	// Deterministically abort AFTER the real auth writes have been queued. The
	// contenders above may serialize before Apply, so they do not prove this path.
	beforeAbort := readConsumer()
	proofsBeforeAbort := countProofs()
	abortInput := makeChallenge("native-consumer-abort")
	consumerAbort := errors.New("injected native consumer abort after auth apply")
	queuedAuthWrites := false
	var abortedProofID string
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		plan, result, err := a.PrepareConsume(ctx, e, abortInput)
		if err != nil {
			return err
		}
		if result.Replayed {
			return errors.New("fresh abort challenge unexpectedly replayed")
		}
		consumer := &consumerContact{}
		if err = a.Transaction().Get(ctx, record.NewRecordWithData(consumerKey, consumer)); err != nil {
			return err
		}
		if *consumer != beforeAbort {
			return c.ErrConflict
		}
		proof, err := a.PreparedProof(plan)
		if err != nil {
			return err
		}
		if proof.ContactHandle != consumer.Handle || proof.ContactValueGeneration != consumer.ValueGeneration {
			return c.ErrConflict
		}
		if err = a.Apply(ctx, plan); err != nil {
			return err
		}
		queuedAuthWrites = true
		abortedProofID = proof.ID
		return consumerAbort
	})
	if !errors.Is(err, consumerAbort) || !queuedAuthWrites || abortedProofID == "" {
		t.Fatal("native abort did not follow queued auth writes", err)
	}
	if after := readConsumer(); after != beforeAbort || countProofs() != proofsBeforeAbort {
		t.Fatal("aborted native auth writes changed persisted proof or consumer state", after)
	}
	if err = native.Get(ctx, record.NewRecordWithData(f.service.key("proofs", abortedProofID), &envelope{})); !record.IsNotFound(err) {
		t.Fatal("queued proof survived native consumer abort", err)
	}
	if err = consume(abortInput, beforeAbort.Generation); err != nil {
		t.Fatal("exact confirmation could not commit after native abort", err)
	}
	committed := readConsumer()
	if committed.Generation != beforeAbort.Generation+1 || committed.Attachments != beforeAbort.Attachments+1 || committed.Proof == "" || committed.Proof == beforeAbort.Proof || countProofs() != proofsBeforeAbort+1 {
		t.Fatal("retry after native abort did not commit exactly once", committed)
	}
	if err = consume(abortInput, beforeAbort.Generation); err != nil || !observed.Replayed || observed.ProofID != committed.Proof {
		t.Fatal("committed abort-retry confirmation was not recoverable", observed, err)
	}
	if after := readConsumer(); after != committed || countProofs() != proofsBeforeAbort+1 {
		t.Fatal("exact abort-retry replay reapplied native proof or linkage", after)
	}
	t.Logf("native queued-auth rollback: absent_aborted_proof=true generation=%d attachments=%d proofs=%d", committed.Generation, committed.Attachments, proofsBeforeAbort+1)
}
