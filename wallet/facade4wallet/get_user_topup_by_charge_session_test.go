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

func chargeLookupFixture() (*topupChargeDbo, *dbo4wallet.WalletTransactionDbo) {
	at := time.Date(2026, 11, 11, 22, 0, 0, 123000, time.UTC)
	m := &topupChargeDbo{Currency: "EUR", Amount: 400, TransactionID: "committed-row", PaymentMode: "test"}
	m.CreatedAt = at
	d := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Operation: dbo4wallet.TopupOperation, Currency: "EUR", Amount: 400, PaymentMode: "test", ProviderPaymentChargeID: "pi_original", MessengerChargeID: "messenger-secondary", Balance: 400, Seq: 1, Result: &dbo4wallet.WalletMoveResult{Balance: 400, Available: 400, CashIn: 400, Seq: 1}}
	d.CreatedAt = at
	return m, d
}
func TestGetUserTopupByChargeInSessionExactReadsAndDetachedData(t *testing.T) {
	for _, choice := range []string{"provider", "messenger", "legacy-mode"} {
		t.Run(choice, func(t *testing.T) {
			m, d := chargeLookupFixture()
			charge := "pi_original"
			if choice == "messenger" {
				d.ProviderPaymentChargeID = ""
				charge = d.MessengerChargeID
			}
			if choice == "legacy-mode" {
				m.PaymentMode, d.PaymentMode = "", ""
				d.Result = nil
			}
			c := facade.NewContextWithUserID(t.Context(), "buyer") // No DB binding.
			calls := 0
			reads := &selectedTransactionSession{get: func(got context.Context, r record.Record) error {
				calls++
				if got != c {
					t.Fatal("context replaced")
				}
				switch calls {
				case 1:
					if r.Key().String() != newTopupChargeKey("buyer", charge).String() {
						t.Fatal("wrong charge/principal key")
					}
					*r.Data().(*topupChargeDbo) = *m
				case 2:
					if r.Key().String() != dal4wallet.NewTransactionEntry("buyer", m.TransactionID, new(dbo4wallet.WalletTransactionDbo)).Key.String() {
						t.Fatal("wrong native row/principal")
					}
					*r.Data().(*dbo4wallet.WalletTransactionDbo) = *d
				default:
					t.Fatal("extra read")
				}
				return nil
			}}
			got, err := GetUserTopupByChargeInSession(c, reads, charge)
			if err != nil || calls != 2 || got.ID != m.TransactionID || !reflect.DeepEqual(got.Data, d) {
				t.Fatalf("recovery lookup %+v %v", got, err)
			}
			got.Data.Amount = 1
			if d.Amount != 400 {
				t.Fatal("row data aliases session")
			}
			if d.Result != nil {
				got.Data.Result.CashIn = 1
				if d.Result.CashIn != 400 {
					t.Fatal("result aliases session")
				}
			}
		})
	}
}

func chargeLookupPersistedRoundtrip(t *testing.T, db dal.DB, user string) {
	t.Helper()
	m, d := chargeLookupFixture()
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(c, record.NewRecordWithData(newTopupChargeKey(user, "pi_original"), m)); err != nil {
			return err
		}
		return tx.Insert(c, dal4wallet.NewTransactionEntry(user, m.TransactionID, d).Record)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		got, err := GetUserTopupByChargeInSession(facade.NewContextWithUserID(c, user), tx, "pi_original")
		if err != nil {
			return err
		}
		if got.ID != m.TransactionID || !reflect.DeepEqual(got.Data, d) {
			t.Fatal("actual persisted lookup lost origin")
		}
		if _, err = GetUserTopupByChargeInSession(facade.NewContextWithUserID(c, user+"-foreign"), tx, "pi_original"); err == nil || !record.IsNotFound(err) {
			t.Fatal("foreign charge marker accepted", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestGetUserTopupByChargeInSessionMemoryRoundtrip(t *testing.T) {
	chargeLookupPersistedRoundtrip(t, sneatcoretesting.NewMemoryDB(), "charge-owner")
}

func TestGetUserTopupByChargeInSessionCorruptionAndReadFailure(t *testing.T) {
	for _, damage := range []string{"marker-currency", "marker-amount", "marker-id", "marker-mode", "marker-time", "row-currency", "row-amount", "row-mode", "row-type", "row-operation", "row-charge", "row-scope", "row-time", "secondary-is-not-primary", "principal-changed", "marker-read-error", "row-read-error"} {
		t.Run(damage, func(t *testing.T) {
			m, d := chargeLookupFixture()
			charge := "pi_original"
			c := &selectedTransactionContext{ContextWithUser: facade.NewContextWithUserID(t.Context(), "buyer"), principal: facade.NewUserContext("buyer")}
			switch damage {
			case "marker-currency":
				m.Currency = ""
			case "marker-amount":
				m.Amount = -1
			case "marker-id":
				m.TransactionID = ""
			case "marker-mode":
				m.PaymentMode = "unknown"
			case "marker-time":
				m.CreatedAt = time.Time{}
			case "row-currency":
				d.Currency = "USD"
			case "row-amount":
				d.Amount++
			case "row-mode":
				d.PaymentMode = "live"
			case "row-type":
				d.Type = dbo4wallet.TransactionTypeDebit
			case "row-operation":
				d.Operation = "credit"
			case "row-charge":
				d.ProviderPaymentChargeID = "pi_other"
			case "row-scope":
				d.Scope = "foreign"
			case "row-time":
				d.CreatedAt = d.CreatedAt.Add(time.Second)
			case "secondary-is-not-primary":
				charge = d.MessengerChargeID
			}
			sentinel := errors.New("owning read failure")
			calls := 0
			reads := &selectedTransactionSession{get: func(_ context.Context, r record.Record) error {
				calls++
				if calls == 1 {
					if damage == "marker-read-error" {
						return sentinel
					}
					*r.Data().(*topupChargeDbo) = *m
					if damage == "principal-changed" {
						c.principal = facade.NewUserContext("foreign")
					}
					return nil
				}
				if damage == "row-read-error" {
					return sentinel
				}
				*r.Data().(*dbo4wallet.WalletTransactionDbo) = *d
				return nil
			}}
			got, err := GetUserTopupByChargeInSession(c, reads, charge)
			if err == nil || !reflect.DeepEqual(got, dal4wallet.TransactionEntry{}) {
				t.Fatalf("corrupt evidence returned %+v %v", got, err)
			}
			if (damage == "marker-read-error" || damage == "row-read-error") && !errors.Is(err, sentinel) {
				t.Fatal("read error changed", err)
			}
			if damage == "principal-changed" && calls != 1 {
				t.Fatal("changed principal acquired foreign row")
			}
		})
	}
}

func TestGetUserTopupByChargeInSessionMissingDependencies(t *testing.T) {
	good := facade.NewContextWithUserID(t.Context(), "buyer")
	var nilContext *selectedTransactionContext
	var nilReads *selectedTransactionSession
	var nilUser *selectedTransactionUser
	blank := selectedTransactionUser("")
	reads := &selectedTransactionSession{get: func(context.Context, record.Record) error { t.Fatal("invalid input reached session"); return nil }}
	for _, tc := range []struct {
		c      facade.ContextWithUser
		r      dal.ReadSession
		charge string
	}{
		{nil, reads, "charge"}, {nilContext, reads, "charge"}, {good, nil, "charge"}, {good, nilReads, "charge"}, {good, reads, ""},
		{&selectedTransactionContext{ContextWithUser: good}, reads, "charge"}, {&selectedTransactionContext{ContextWithUser: good, principal: nilUser}, reads, "charge"}, {&selectedTransactionContext{ContextWithUser: good, principal: &blank}, reads, "charge"},
	} {
		if _, err := GetUserTopupByChargeInSession(tc.c, tc.r, tc.charge); err == nil {
			t.Fatal("missing dependency accepted")
		}
	}
}

func TestGetUserTopupByChargeInSessionMarkerCannotSelectForeignRow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	m, d := chargeLookupFixture()
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(c, record.NewRecordWithData(newTopupChargeKey("owner", "pi_original"), m)); err != nil {
			return err
		}
		return tx.Insert(c, dal4wallet.NewTransactionEntry("foreign", m.TransactionID, d).Record)
	}); err != nil {
		t.Fatal(err)
	}
	c := facade.NewContextWithUserID(t.Context(), "owner")
	if got, err := GetUserTopupByChargeInSession(c, db, "pi_original"); err == nil || !record.IsNotFound(err) || !reflect.DeepEqual(got, dal4wallet.TransactionEntry{}) {
		t.Fatalf("marker escaped owning user path %+v %v", got, err)
	}
}
