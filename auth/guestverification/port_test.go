// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

type forgedContractPlan struct{}

func (forgedContractPlan) VerificationPlanVersion() int { return 1 }

// The composition root supplies the concrete service once. Every consumer-facing
// callback below uses ONLY contract Producer/Attempt/PreparedPlan/DTO types.
func TestContractOnlyProducerConsumerSameStoreSeam(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "contract-consumer", false)
	b := f.binding(t, e)
	var producer c.Producer = f.service
	if err := producer.Run(ctx, nil); !errors.Is(err, c.ErrInvalid) {
		t.Fatal(err)
	}
	var value c.ContactValue
	var saved c.PreparedPlan
	err := producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		p, out, err := a.PrepareCollect(ctx, e, c.Collect{RequestID: reqID("port-collect"), Channel: c.Phone, Contact: "+3031", ExpiresAt: b.ContactUntil})
		if err != nil {
			return err
		}
		if p.VerificationPlanVersion() != 1 {
			t.Fatal("unsupported plan marker")
		}
		value = out.Current
		saved = p
		if err = a.Apply(ctx, p); err != nil {
			return err
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(fixtureKey("guest_test_contract_consumer", "contact"), &struct {
			Handle  string
			Consent bool
		}{value.Handle, false}))
	})
	if err != nil {
		t.Fatal(err)
	}
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		current, err := a.CurrentContact(ctx, e, value.Handle)
		if err == nil && current != value {
			t.Fatal("contract current value differs")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var started c.ChallengeResult
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		p, out, err := a.PrepareBegin(ctx, e, c.Begin{RequestID: reqID("port-begin"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+3030"})
		if err != nil {
			return err
		}
		started = out
		return a.Apply(ctx, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(time.Minute)
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		p, _, err := a.PrepareResend(ctx, e, c.Resend{RequestID: reqID("port-resend"), Challenge: started.Challenge})
		if err != nil {
			return err
		}
		return a.Apply(ctx, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(time.Minute)
	if _, err = producer.Resend(ctx, e, c.Resend{RequestID: reqID("port-resend-convenience"), Challenge: started.Challenge}); err != nil {
		t.Fatal(err)
	}
	var canonical string
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		p, out, err := a.PrepareConsume(ctx, e, c.Confirm{RequestID: reqID("port-consume"), Challenge: started.Challenge, Code: f.sender.code("+3030")})
		if err != nil {
			return err
		}
		proof, err := a.PreparedProof(p)
		if err != nil {
			return err
		}
		if proof.ID != out.ProofID || proof.Subject == "" {
			t.Fatal("contract proof authority missing")
		}
		canonical = proof.Subject
		if err = a.Apply(ctx, p); err != nil {
			return err
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(fixtureKey("guest_test_contract_consumer", "identity"), &struct{ Subject string }{canonical}))
	})
	if err != nil {
		t.Fatal(err)
	}
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		proof, err := a.CurrentIdentity(ctx, e)
		if err == nil && proof.Subject != canonical {
			t.Fatal("contract canonical subject changed")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	contactChallenge, err := producer.Begin(ctx, e, c.Begin{RequestID: reqID("port-contact-begin"), Channel: c.Phone, Purpose: c.VerifyContact, ContactHandle: value.Handle})
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := producer.Confirm(ctx, e, c.Confirm{RequestID: reqID("port-contact-confirm"), Challenge: contactChallenge.Challenge, Code: f.sender.code("+3031")})
	if err != nil {
		t.Fatal(err)
	}
	err = producer.Run(ctx, func(ctx context.Context, a c.Attempt) error {
		proof, err := a.CurrentContactProof(ctx, e, value.Handle, confirmed.ProofID)
		if err != nil {
			return err
		}
		if proof.ContactHandle != value.Handle || proof.Subject != "" {
			t.Fatal("contact proof changed identity")
		}
		if err = a.Apply(ctx, forgedContractPlan{}); !errors.Is(err, c.ErrOrder) {
			t.Fatal("forged marker granted a plan", err)
		}
		if _, err = a.PreparedProof(forgedContractPlan{}); !errors.Is(err, c.ErrOrder) {
			t.Fatal("forged marker granted proof", err)
		}
		if err = a.Apply(ctx, saved); !errors.Is(err, c.ErrOrder) {
			t.Fatal("old-attempt contract plan applied", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
