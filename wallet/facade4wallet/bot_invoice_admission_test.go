package facade4wallet

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func invoiceBinding() BotWalletInvoiceBinding {
	return BotWalletInvoiceBinding{AppUserID: "original-user", MessengerUserID: "1234", BotPlatform: "telegram", BotCode: "SneatBot", PaymentMode: PaymentModeTest, Currency: "XTR", Amount: 100}
}
func invoiceContext(db dal.DB, userID string) facade.ContextWithUser {
	return facade.NewContextWithUserID(withDB(db, nil), userID)
}
func seedInvoiceUser(t *testing.T, db dal.DB, userID string) {
	t.Helper()
	u := dbo4userus.NewUserEntry(userID)
	u.Data.ContactBase = briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Type: briefs4contactus.ContactTypePerson, Gender: "unknown", AgeGroup: "unknown", Names: &person.NameFields{FirstName: "Test"}}, Status: briefs4contactus.ContactStatusActive}
	u.Data.CountryID = with.UnknownCountryID
	u.Data.CreatedAt = time.Now()
	u.Data.CreatedBy = userID
	u.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
	if err := u.Data.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(ctx, u.Record) }); err != nil {
		t.Fatal(err)
	}
}
func readInvoiceWallet(t *testing.T, db dal.DB, userID string) dbo4wallet.WalletItem {
	t.Helper()
	u := dbo4userus.NewUserEntry(userID)
	if err := db.Get(t.Context(), u.Record); err != nil {
		t.Fatal(err)
	}
	return u.Data.Wallet["sneat:XTR"]
}

func TestBotWalletInvoiceFreshNativeRoundTripAndRetainedUserFence(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	b := invoiceBinding()
	seedInvoiceUser(t, db, b.AppUserID)
	seedInvoiceUser(t, db, "recreated-user")
	ctx := invoiceContext(db, b.AppUserID)
	payload, err := IssueBotWalletInvoice(ctx, b, "")
	if err != nil {
		t.Fatal(err)
	}
	if !IsBotWalletInvoicePayload(payload) || strings.Contains(payload, b.AppUserID) || strings.Contains(payload, b.MessengerUserID) {
		t.Fatal("invoice payload exposes identity")
	}
	if err := ValidateBotWalletInvoice(ctx, b, payload); err != nil {
		t.Fatal(err)
	}
	request := BotWalletInvoiceSettlement{Product: "sneat", Binding: b, InvoicePayload: payload, MessengerChargeID: "tg_original"}
	got, err := SettleBotWalletInvoice(ctx, request)
	if err != nil || got.TransactionID == "" || got.Balance != 100 || got.AlreadyProcessed || got.ContinuationPayload != "" {
		t.Fatalf("settlement=%+v %v", got, err)
	}
	if err := ValidateBotWalletInvoice(ctx, b, payload); err == nil {
		t.Fatal("consumed invoice accepted another checkout")
	}
	// Intervening legitimate activity overwrites LastTransaction; receipt replay
	// remains an exact consumed-admission acknowledgement, without another credit.
	nextPayload, err := IssueBotWalletInvoice(ctx, b, "")
	if err != nil {
		t.Fatal(err)
	}
	next := request
	next.InvoicePayload = nextPayload
	next.MessengerChargeID = "tg_next"
	if _, err := SettleBotWalletInvoice(ctx, next); err != nil {
		t.Fatal(err)
	}
	replay, err := SettleBotWalletInvoice(ctx, request)
	if err != nil || !replay.AlreadyProcessed || replay.TransactionID != got.TransactionID {
		t.Fatalf("replay=%+v %v", replay, err)
	}
	if wallet := readInvoiceWallet(t, db, b.AppUserID); wallet.Balance != 200 || wallet.CashIn != 200 {
		t.Fatalf("wallet=%+v", wallet)
	}
	request.MessengerChargeID = "tg_changed"
	if _, err := SettleBotWalletInvoice(ctx, request); err == nil {
		t.Fatal("consumed invoice rebound to new charge")
	}
	// Empty recreated bot/global journals cannot relocate the original proof.
	request.MessengerChargeID = "tg_original"
	request.Binding.AppUserID = "recreated-user"
	if err := ValidateBotWalletInvoice(invoiceContext(db, "recreated-user"), request.Binding, payload); err == nil {
		t.Fatal("rebound native UID accepted")
	}
	if _, err := SettleBotWalletInvoice(invoiceContext(db, "recreated-user"), request); err == nil {
		t.Fatal("rebound native UID credited")
	}
	if wallet := readInvoiceWallet(t, db, "recreated-user"); wallet.Balance != 0 || wallet.CashIn != 0 {
		t.Fatalf("recreated wallet=%+v", wallet)
	}
}

func TestBotWalletInvoiceRejectsOldPayloadsAndBindingChanges(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	b := invoiceBinding()
	seedInvoiceUser(t, db, b.AppUserID)
	ctx := invoiceContext(db, b.AppUserID)
	payload, err := IssueBotWalletInvoice(ctx, b, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"topped_up", "legacy:w1", botWalletInvoicePrefix + "short", botWalletInvoicePrefix + strings.Repeat("A", 26) + "/foreign", botWalletInvoicePrefix + strings.Repeat("A", 65), botWalletInvoicePrefix + strings.Repeat("1", 26)} {
		if err := ValidateBotWalletInvoice(ctx, b, old); err == nil {
			t.Fatalf("old/malformed checkout accepted: %s", old)
		}
		if _, err := SettleBotWalletInvoice(ctx, BotWalletInvoiceSettlement{Product: "sneat", Binding: b, InvoicePayload: old, MessengerChargeID: "old_charge"}); err == nil {
			t.Fatalf("old/malformed receipt credited: %s", old)
		}
	}
	for _, change := range []func(*BotWalletInvoiceBinding){func(v *BotWalletInvoiceBinding) { v.AppUserID = "other" }, func(v *BotWalletInvoiceBinding) { v.MessengerUserID = "other" }, func(v *BotWalletInvoiceBinding) { v.BotCode = "other" }, func(v *BotWalletInvoiceBinding) { v.BotPlatform = "other" }, func(v *BotWalletInvoiceBinding) { v.PaymentMode = PaymentModeLive }, func(v *BotWalletInvoiceBinding) { v.Amount++ }, func(v *BotWalletInvoiceBinding) { v.Currency = "EUR" }} {
		bad := b
		change(&bad)
		if err := ValidateBotWalletInvoice(ctx, bad, payload); err == nil {
			t.Fatal("mismatched precheckout accepted")
		}
		if _, err := SettleBotWalletInvoice(ctx, BotWalletInvoiceSettlement{Product: "sneat", Binding: bad, InvoicePayload: payload, MessengerChargeID: "charge"}); err == nil {
			t.Fatal("mismatched settlement credited")
		}
	}
	if wallet := readInvoiceWallet(t, db, b.AppUserID); wallet.Balance != 0 || wallet.CashIn != 0 {
		t.Fatal(wallet)
	}
}

type invoiceFaultDB struct {
	dal.DB
	fault string
}
type invoiceFaultTx struct {
	dal.ReadwriteTransaction
	fault string
}

var errInvoiceStore = errors.New("invoice store failure")

func (db invoiceFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := worker(ctx, invoiceFaultTx{tx, db.fault})
		if err == nil && db.fault == "commit" {
			return errInvoiceStore
		}
		return err
	}, opts...)
}
func (tx invoiceFaultTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	if tx.fault == "insert" {
		return errInvoiceStore
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}
func (tx invoiceFaultTx) Set(ctx context.Context, r record.Record) error {
	if tx.fault == "consume" && r.Key().Collection() == BotWalletInvoiceAdmissionsCollection {
		return errInvoiceStore
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}
func (tx invoiceFaultTx) Update(ctx context.Context, key *record.Key, u []update.Update, opts ...dal.Precondition) error {
	if tx.fault == "wallet" {
		return errInvoiceStore
	}
	return tx.ReadwriteTransaction.Update(ctx, key, u, opts...)
}

func TestBotWalletInvoiceTransactionalFailureCannotConsumeOrCredit(t *testing.T) {
	for _, fault := range []string{"insert", "consume", "wallet", "commit"} {
		t.Run(fault, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			b := invoiceBinding()
			seedInvoiceUser(t, raw, b.AppUserID)
			payload, err := IssueBotWalletInvoice(invoiceContext(raw, b.AppUserID), b, "")
			if err != nil {
				t.Fatal(err)
			}
			request := BotWalletInvoiceSettlement{Product: "sneat", Binding: b, InvoicePayload: payload, MessengerChargeID: "charge_fault"}
			if got, err := SettleBotWalletInvoice(invoiceContext(invoiceFaultDB{raw, fault}, b.AppUserID), request); !errors.Is(err, errInvoiceStore) || got.TransactionID != "" {
				t.Fatalf("failed settlement=%+v %v", got, err)
			}
			if wallet := readInvoiceWallet(t, raw, b.AppUserID); wallet.Balance != 0 || wallet.CashIn != 0 {
				t.Fatalf("failed transaction credited wallet: %+v", wallet)
			}
			if err := ValidateBotWalletInvoice(invoiceContext(raw, b.AppUserID), b, payload); err != nil {
				t.Fatalf("failed transaction consumed admission: %v", err)
			}
			if got, err := SettleBotWalletInvoice(invoiceContext(raw, b.AppUserID), request); err != nil || got.AlreadyProcessed || got.Balance != 100 {
				t.Fatalf("fresh retry=%+v %v", got, err)
			}
		})
	}
}

func TestBotWalletInvoiceIssuanceAndStoreFailuresFailBeforePayment(t *testing.T) {
	b := invoiceBinding()
	db := sneatcoretesting.NewMemoryDB()
	ctx := invoiceContext(db, b.AppUserID)
	for _, edit := range []func(*BotWalletInvoiceBinding){func(v *BotWalletInvoiceBinding) { v.Amount = 0 }, func(v *BotWalletInvoiceBinding) { v.Currency = "COIN" }, func(v *BotWalletInvoiceBinding) { v.BotCode = "bad/path" }, func(v *BotWalletInvoiceBinding) { v.MessengerUserID = " " }, func(v *BotWalletInvoiceBinding) { v.PaymentMode = "" }} {
		bad := b
		edit(&bad)
		if payload, err := IssueBotWalletInvoice(ctx, bad, ""); err == nil || payload != "" {
			t.Fatal("invalid issuance returned payable payload")
		}
	}
	if payload, err := IssueBotWalletInvoice(ctx, b, "unsupported:continuation"); err == nil || payload != "" {
		t.Fatal("unsupported continuation became payable")
	}
	unavailable := facade.NewContextWithUserID(withDB(nil, errInvoiceStore), b.AppUserID)
	if payload, err := IssueBotWalletInvoice(unavailable, b, ""); !errors.Is(err, errInvoiceStore) || payload != "" {
		t.Fatalf("unavailable issuance=%s %v", payload, err)
	}
	if err := ValidateBotWalletInvoice(unavailable, b, botWalletInvoicePrefix+strings.Repeat("A", 26)); !errors.Is(err, errInvoiceStore) {
		t.Fatal(err)
	}
	if payload, err := IssueBotWalletInvoice(invoiceContext(invoiceFaultDB{db, "insert"}, b.AppUserID), b, ""); !errors.Is(err, errInvoiceStore) || payload != "" {
		t.Fatalf("failed insert issued payload=%s %v", payload, err)
	}
}

func TestBotWalletInvoiceRejectsPartialConsumptionAndMissingCharge(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	b := invoiceBinding()
	seedInvoiceUser(t, db, b.AppUserID)
	ctx := invoiceContext(db, b.AppUserID)
	payload, err := IssueBotWalletInvoice(ctx, b, "")
	if err != nil {
		t.Fatal(err)
	}
	request := BotWalletInvoiceSettlement{Product: "sneat", Binding: b, InvoicePayload: payload}
	if _, err := SettleBotWalletInvoice(ctx, request); err == nil {
		t.Fatal("missing messenger charge accepted")
	}
	key := botWalletInvoiceAdmissionKey(b.AppUserID, payload)
	var a botWalletInvoiceAdmission
	if err := db.Get(t.Context(), record.NewRecordWithData(key, &a)); err != nil {
		t.Fatal(err)
	}
	a.ContinuationPayload = "unsupported:workflow"
	if err := db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, &a))
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBotWalletInvoice(ctx, b, payload); err == nil {
		t.Fatal("unbacked continuation approved before payment")
	}
	request.MessengerChargeID = "uncommitted_charge"
	if _, err := SettleBotWalletInvoice(ctx, request); err == nil {
		t.Fatal("unbacked continuation consumed a payment")
	}
	a.ContinuationPayload = ""
	a.MessengerChargeID = "uncommitted_charge"
	if err := db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, &a))
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBotWalletInvoice(ctx, b, payload); err == nil {
		t.Fatal("partial consumption approved")
	}
	request.MessengerChargeID = "uncommitted_charge"
	if _, err := SettleBotWalletInvoice(ctx, request); err == nil {
		t.Fatal("partial consumption credited")
	}
	if wallet := readInvoiceWallet(t, db, b.AppUserID); wallet.Balance != 0 || wallet.CashIn != 0 {
		t.Fatal(wallet)
	}
}
