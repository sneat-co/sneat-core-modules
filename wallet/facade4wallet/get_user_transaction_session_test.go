// Copyright 2026 Sneat
package facade4wallet

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type selectedTransactionSession struct {
	dal.ReadSession
	get func(context.Context, record.Record) error
}

func (s *selectedTransactionSession) Get(c context.Context, r record.Record) error {
	return s.get(c, r)
}

type selectedTransactionContext struct {
	facade.ContextWithUser
	principal facade.UserContext
}

func (c *selectedTransactionContext) User() facade.UserContext { return c.principal }

type selectedTransactionUser string

func (u *selectedTransactionUser) GetUserID() string { return string(*u) }

func TestGetUserTransactionInSessionExactDetachedData(t *testing.T) {
	for _, receipt := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "recorded"}[receipt], func(t *testing.T) {
			// Deliberately no database binding: opening GetSneatDB cannot satisfy this read.
			c := facade.NewContextWithUserID(t.Context(), "selected-user")
			at := time.Date(2026, 11, 11, 21, 0, 0, 123000, time.UTC)
			original := dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Operation: "topup", Currency: "committedme:EUR", Scope: "committedme", Amount: 400, Balance: 300, Seq: 5, PaymentMode: "test", ProviderPaymentChargeID: "pi_charge", MessengerChargeID: "stars-charge", AppID: "origin-app", AppPlatform: "telegram", MessengerUserID: "origin-payer", InvoicePayload: "original-invoice", IsRefunded: true, RefundedAt: &at}
			original.CreatedAt = at
			if receipt {
				original.Result = &dbo4wallet.WalletMoveResult{Balance: 300, Held: 400, Available: -100, CashIn: 900, CashOut: 600, Seq: 5, Recovered: 100}
			}
			calls := 0
			reads := &selectedTransactionSession{get: func(actual context.Context, r record.Record) error {
				calls++
				if actual != c || r.Key().String() != dal4wallet.NewTransactionEntry("selected-user", "selected-id", new(dbo4wallet.WalletTransactionDbo)).Key.String() {
					t.Fatal("read escaped exact session/principal identity")
				}
				*r.Data().(*dbo4wallet.WalletTransactionDbo) = original
				return nil
			}}
			got, err := GetUserTransactionInSession(c, reads, "selected-id")
			if err != nil || calls != 1 || got.ID != "selected-id" || !reflect.DeepEqual(*got.Data, original) {
				t.Fatalf("selected data lost %+v %v", got, err)
			}
			got.Data.Amount = 1
			*got.Data.RefundedAt = at.Add(time.Hour)
			if receipt {
				got.Data.Result.CashIn = 1
				if original.Result.CashIn != 900 {
					t.Fatal("returned result aliases session data")
				}
			}
			if original.Amount != 400 || *original.RefundedAt != at {
				t.Fatal("returned row aliases session data")
			}
			original.ProviderPaymentChargeID = "changed"
			if got.Data.ProviderPaymentChargeID != "pi_charge" {
				t.Fatal("session owns returned data")
			}
		})
	}
}

func selectedTransactionSessionRoundtrip(t *testing.T, db dal.DB, user string) {
	t.Helper()
	seedNamedTxn(t, db, user, "same-id", "pi_owned", 1050)
	seedNamedTxn(t, db, user+"-foreign", "same-id", "pi_foreign", 9999)
	err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		principal := facade.NewContextWithUserID(c, user)
		got, err := GetUserTransactionInSession(principal, tx, "same-id")
		if err != nil {
			return err
		}
		if got.Data.Amount != 1050 || got.Data.ProviderPaymentChargeID != "pi_owned" || got.Data.Result != nil {
			t.Fatalf("wrong selected origin %+v", got.Data)
		}
		missing := facade.NewContextWithUserID(c, user+"-absent")
		if _, err = GetUserTransactionInSession(missing, tx, "same-id"); err == nil || !record.IsNotFound(err) {
			t.Fatalf("foreign owner read accepted: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestGetUserTransactionInSessionMemoryRoundtrip(t *testing.T) {
	selectedTransactionSessionRoundtrip(t, sneatcoretesting.NewMemoryDB(), "session-user")
}

func TestGetUserTransactionInSessionInvalidAndReadFailure(t *testing.T) {
	good := facade.NewContextWithUserID(t.Context(), "buyer")
	var nilContext *selectedTransactionContext
	var nilSession *selectedTransactionSession
	var nilUser *selectedTransactionUser
	blank := selectedTransactionUser("")
	calls := 0
	reads := &selectedTransactionSession{get: func(context.Context, record.Record) error { calls++; return errors.New("unexpected read") }}
	for _, tc := range []struct {
		name string
		c    facade.ContextWithUser
		r    dal.ReadSession
		id   string
	}{
		{"nil-context", nil, reads, "id"}, {"typed-nil-context", nilContext, reads, "id"},
		{"nil-session", good, nil, "id"}, {"typed-nil-session", good, nilSession, "id"}, {"empty-id", good, reads, ""},
		{"nil-user", &selectedTransactionContext{ContextWithUser: good}, reads, "id"},
		{"typed-nil-user", &selectedTransactionContext{ContextWithUser: good, principal: nilUser}, reads, "id"},
		{"empty-user", &selectedTransactionContext{ContextWithUser: good, principal: &blank}, reads, "id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetUserTransactionInSession(tc.c, tc.r, tc.id)
			if err == nil || !reflect.DeepEqual(got, dal4wallet.TransactionEntry{}) {
				t.Fatalf("invalid dependency accepted %+v %v", got, err)
			}
		})
	}
	if calls != 0 {
		t.Fatal("invalid selection reached session")
	}
	sentinel := errors.New("owning read failure")
	reads.get = func(context.Context, record.Record) error { return sentinel }
	got, err := GetUserTransactionInSession(good, reads, "id")
	if !errors.Is(err, sentinel) || !reflect.DeepEqual(got, dal4wallet.TransactionEntry{}) {
		t.Fatalf("read failure changed %+v %v", got, err)
	}
}
