package facade4wallet_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// Compile-time check that facade4wallet.GrantInviteGiftTx satisfies
// facade4invitus.InviteGiftGranter.
var _ facade4invitus.InviteGiftGranter = facade4wallet.GrantInviteGiftTx

// strictFirestoreTxDB wraps a dal.DB so every ReadwriteTransaction enforces
// Firestore transaction rules:
//  1. Every read must precede every write (AC8).
//  2. No document path may be written twice in one transaction.
//  3. No Update call may contain duplicate or prefixing field paths.
type strictFirestoreTxDB struct {
	dal.DB
	t *testing.T
}

func (db *strictFirestoreTxDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		stx := &strictFirestoreTx{
			ReadwriteTransaction: tx,
			t:                    db.t,
			writtenPaths:         make(map[string]string),
		}
		return worker(c, stx)
	}, options...)
}

type strictFirestoreTx struct {
	dal.ReadwriteTransaction
	t            *testing.T
	wrote        bool
	firstWriteOp string
	writtenPaths map[string]string
}

func (tx *strictFirestoreTx) checkRead(op string, target string) error {
	if tx.wrote {
		err := fmt.Errorf("firestore violation: read %s(%s) after write %s", op, target, tx.firstWriteOp)
		tx.t.Errorf("%v", err)
		return err
	}
	return nil
}

func (tx *strictFirestoreTx) recordWrite(op string, key *dalrecord.Key) error {
	path := key.String()
	if prev, dup := tx.writtenPaths[path]; dup {
		err := fmt.Errorf("firestore violation: duplicate write to document %s (%s after %s)", path, op, prev)
		tx.t.Errorf("%v", err)
		return err
	}
	if !tx.wrote {
		tx.wrote = true
		tx.firstWriteOp = fmt.Sprintf("%s(%s)", op, path)
	}
	tx.writtenPaths[path] = op
	return nil
}

func (tx *strictFirestoreTx) checkUpdateFieldPaths(key *dalrecord.Key, updates []update.Update) error {
	paths := make([][]string, 0, len(updates))
	for _, u := range updates {
		var fp []string
		if len(u.FieldPath()) > 0 {
			fp = u.FieldPath()
		} else {
			fp = strings.Split(u.FieldName(), ".")
		}
		paths = append(paths, fp)
	}
	for i := range paths {
		for j := i + 1; j < len(paths); j++ {
			if isPathPrefix(paths[i], paths[j]) || isPathPrefix(paths[j], paths[i]) {
				err := fmt.Errorf("firestore violation: conflicting update field paths %v and %v on %s", paths[i], paths[j], key.String())
				tx.t.Errorf("%v", err)
				return err
			}
		}
	}
	return nil
}

func isPathPrefix(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (tx *strictFirestoreTx) Get(ctx context.Context, r dalrecord.Record) error {
	if err := tx.checkRead("Get", r.Key().String()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Get(ctx, r)
}

func (tx *strictFirestoreTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	if err := tx.checkRead("Exists", key.String()); err != nil {
		return false, err
	}
	return tx.ReadwriteTransaction.Exists(ctx, key)
}

func (tx *strictFirestoreTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if err := tx.checkRead("GetMulti", fmt.Sprintf("%d records", len(records))); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *strictFirestoreTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if err := tx.checkRead("ExecuteQueryToRecordsReader", "query"); err != nil {
		return nil, err
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (tx *strictFirestoreTx) ExecuteQueryToRecordsetReader(ctx context.Context, query dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	if err := tx.checkRead("ExecuteQueryToRecordsetReader", "query"); err != nil {
		return nil, err
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsetReader(ctx, query, options...)
}

func (tx *strictFirestoreTx) Set(ctx context.Context, r dalrecord.Record) error {
	if err := tx.recordWrite("Set", r.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func (tx *strictFirestoreTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		if err := tx.recordWrite("SetMulti", r.Key()); err != nil {
			return err
		}
	}
	return tx.ReadwriteTransaction.SetMulti(ctx, records)
}

func (tx *strictFirestoreTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	if err := tx.recordWrite("Insert", r.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (tx *strictFirestoreTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	for _, r := range records {
		if err := tx.recordWrite("InsertMulti", r.Key()); err != nil {
			return err
		}
	}
	return tx.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (tx *strictFirestoreTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := tx.checkUpdateFieldPaths(key, updates); err != nil {
		return err
	}
	if err := tx.recordWrite("Update", key); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (tx *strictFirestoreTx) UpdateRecord(ctx context.Context, r dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := tx.checkUpdateFieldPaths(r.Key(), updates); err != nil {
		return err
	}
	if err := tx.recordWrite("UpdateRecord", r.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (tx *strictFirestoreTx) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	for _, k := range keys {
		if err := tx.checkUpdateFieldPaths(k, updates); err != nil {
			return err
		}
		if err := tx.recordWrite("UpdateMulti", k); err != nil {
			return err
		}
	}
	return tx.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (tx *strictFirestoreTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	if err := tx.recordWrite("Delete", key); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx *strictFirestoreTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	for _, k := range keys {
		if err := tx.recordWrite("DeleteMulti", k); err != nil {
			return err
		}
	}
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func seedUser(t *testing.T, db dal.DB, uid string) {
	t.Helper()
	u := dbo4userus.NewUserEntry(uid)
	u.Data.Type = briefs4contactus.ContactTypePerson
	u.Data.Status = dbmodels.StatusActive
	u.Data.Names = &person.NameFields{FirstName: "Test", LastName: "User"}
	u.Data.Gender = "unknown"
	u.Data.AgeGroup = "unknown"
	u.Data.CountryID = with.UnknownCountryID
	u.Data.CreatedBy = uid
	u.Data.CreatedAt = time.Now().UTC()
	u.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
	require.NoError(t, u.Data.Validate())
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, u.Record)
	}))
}

func createGiftedInvite(t *testing.T, svc *facade4invitus.Service, inviterUID string, limit int, gift *dbo4invitus.InviteGift) (string, string) {
	return createInviteForProduct(t, svc, inviterUID, limit, gift, "committedme")
}

func createInviteForProduct(t *testing.T, svc *facade4invitus.Service, inviterUID string, limit int, gift *dbo4invitus.InviteGift, product string) (string, string) {
	t.Helper()
	id, err := facade4invitus.NewMassInviteID()
	require.NoError(t, err)
	const pin = "4321"
	req := facade4invitus.CreateMassInviteRequest{
		Invite: dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{
				Type:    dbo4invitus.InviteTypeMass,
				Channel: "link",
				From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: inviterUID, Title: "Host"}},
			},
			FromUserID: inviterUID,
			Status:     dbo4invitus.InviteStatusPending,
			Pin:        pin,
			Limit:      limit,
			TargetType: dbo4invitus.TargetTypeCMVoucher,
			TargetIDs:  []string{"v1", "1"},
			Gift:       gift,
			Product:    product,
		},
	}
	inviterCtx := facade.NewContextWithUserID(t.Context(), inviterUID)
	resp, err := svc.CreateMassInviteWithID(inviterCtx, id, req, func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "server"}
	})
	require.NoError(t, err)
	return resp.Invite.ID, pin
}

func readWallet(t *testing.T, db dal.DB, uid, currency string) dbo4wallet.WalletItem {
	t.Helper()
	u := dbo4userus.NewUserEntry(uid)
	require.NoError(t, db.Get(t.Context(), u.Record))
	return u.Data.Wallet["committedme:"+currency]
}

func readProductWallet(t *testing.T, db dal.DB, uid, product string) map[string]dbo4wallet.WalletItem {
	t.Helper()
	u := dbo4userus.NewUserEntry(uid)
	require.NoError(t, db.Get(t.Context(), u.Record))
	return u.Data.Wallet
}

// The same invite type serves two products: the gift lands in the product named
// on the invite. A gifted create without a product is refused, and a legacy
// invite (no product) is accepted with no gift.
func TestInviteGiftE2E_ProductPicksTheWallet(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	svc := facade4invitus.NewService(&strictFirestoreTxDB{DB: rawDB, t: t})
	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	t.Cleanup(func() { facade4invitus.SetInviteGiftGranter(nil) })
	for _, u := range []string{"u-cm", "u-qs", "u-legacy"} {
		seedUser(t, rawDB, u)
	}
	gift := func() *dbo4invitus.InviteGift {
		return &dbo4invitus.InviteGift{Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 900}
	}
	claim := func(uid, inviteID, pin string) {
		_, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), uid), facade4invitus.ClaimInviteRequest{
			InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
			Operation:     facade4invitus.InviteClaimOperationAccept,
		})
		require.NoError(t, err)
	}

	cmID, cmPin := createInviteForProduct(t, svc, "u-host", 1, gift(), "committedme")
	claim("u-cm", cmID, cmPin)
	w := readProductWallet(t, rawDB, "u-cm", "committedme")
	assert.Equal(t, 900, w["committedme:EUR"].PromoAmount)
	assert.Len(t, w, 1)

	qsID, qsPin := createInviteForProduct(t, svc, "u-host", 1, gift(), "qnastage")
	claim("u-qs", qsID, qsPin)
	w = readProductWallet(t, rawDB, "u-qs", "qnastage")
	assert.Equal(t, 900, w["qnastage:EUR"].PromoAmount)
	assert.Len(t, w, 1)

	// Creating a gifted invite without a product is refused.
	noProductID, err := facade4invitus.NewMassInviteID()
	require.NoError(t, err)
	_, err = svc.CreateMassInviteWithID(facade.NewContextWithUserID(t.Context(), "u-host"), noProductID, facade4invitus.CreateMassInviteRequest{
		Invite: dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link",
				From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-host", Title: "Host"}}},
			Status: dbo4invitus.InviteStatusPending, Pin: "4321", Limit: 1, TargetType: dbo4invitus.TargetTypeCMVoucher, TargetIDs: []string{"v1", "1"},
			Gift: gift(),
		},
	}, nil)
	require.ErrorIs(t, err, facade4invitus.ErrInviteGiftNeedsProduct)

	// A legacy invite with a gift but no product: accepted, no credit.
	legacyID, legacyPin := createInviteForProduct(t, svc, "u-host", 1, gift(), "committedme")
	stored := facade4invitus.NewInviteEntry(legacyID)
	require.NoError(t, rawDB.Get(t.Context(), stored.Record))
	stored.Data.Product = ""
	require.NoError(t, rawDB.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, stored.Record)
	}))
	claim("u-legacy", legacyID, legacyPin)
	assert.Empty(t, readProductWallet(t, rawDB, "u-legacy", ""))
}

// AC2, AC3, AC8, AC9: End-to-end single-use gifted invite with real invitus + real wallet granter
// + real join-invite referral hook, asserted through the strict Firestore transaction double.
func TestInviteGiftE2E_SingleUseAndReadBeforeWrite(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	t.Cleanup(func() {
		facade4invitus.SetInviteGiftGranter(nil)
		facade4invitus.SetJoinInviteReferralHook(nil)
	})

	// Install a real join-invite referral hook too so we prove invite + wallet + referral
	// all preserve read-before-write and single-write-per-doc in the same transaction.
	joinHook, err := referral4invitus.NewJoinInviteHook(
		referral4invitus.Config{
			IDKey:    []byte("0123456789abcdef0123456789abcdef"),
			Products: []string{"commitius"},
			Store:    referral4invitus.NewStore(),
		},
		referral4invitus.JoinPorts{
			ProductOf: func(inv dbo4invitus.InviteDbo) (string, bool) {
				return "commitius", inv.TargetType == dbo4invitus.TargetTypeCMVoucher
			},
			IsNewToProduct: func(context.Context, dal.ReadSession, string, string) (bool, error) {
				return true, nil
			},
		},
	)
	require.NoError(t, err)
	facade4invitus.SetJoinInviteReferralHook(joinHook)

	seedUser(t, rawDB, "u-alice")
	seedUser(t, rawDB, "u-bob")

	inviteID, pin := createGiftedInvite(t, svc, "u-host", 1, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
		ExpiresDays: 90,
	})

	// AC2 + AC8: Alice accepts and gets €15.00 EUR promo credit expiring in 90 days.
	before := time.Now().UTC()
	claimed, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-alice"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	after := time.Now().UTC()
	require.NoError(t, err)
	assert.Equal(t, 1, claimed.Data.AcceptedCount)
	assert.Equal(t, []string{"u-alice"}, claimed.Data.AcceptedByUserIDs)

	aliceWallet := readWallet(t, rawDB, "u-alice", dbo4wallet.EUR)
	assert.Equal(t, 1500, aliceWallet.PromoAmount)
	assert.Equal(t, 0, aliceWallet.Balance)
	require.Len(t, aliceWallet.Promos, 1)
	credit := aliceWallet.Promos[0]
	assert.Equal(t, "invitus:gift:"+inviteID, credit.ID)
	assert.Equal(t, 1500, credit.Amount)
	assert.Equal(t, 1500, credit.Remaining)
	assert.Equal(t, dbo4wallet.EUR, credit.Currency)
	assert.Equal(t, dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: inviteID}, credit.Source)
	require.NotNil(t, credit.ExpiresAt)
	wantMin := before.Add(90 * 24 * time.Hour).Truncate(time.Microsecond)
	wantMax := after.Add(90 * 24 * time.Hour).Add(time.Microsecond)
	assert.False(t, credit.ExpiresAt.Before(wantMin), "expiresAt %v before %v", credit.ExpiresAt, wantMin)
	assert.False(t, credit.ExpiresAt.After(wantMax), "expiresAt %v after %v", credit.ExpiresAt, wantMax)

	// Verify referral candidate was also written in the same transaction.
	rec, err := referral4invitus.NewStore().ReadTx(t.Context(), rawDB, "u-alice", "commitius")
	require.NoError(t, err)
	require.Len(t, rec.Candidates, 1)
	assert.Equal(t, "u-host", rec.Candidates[0].ReferrerID)

	// AC3: Bob tries to accept the Limit: 1 invite -> refused, gets no credit.
	_, err = svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-bob"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, facade4invitus.ErrInviteLimitReached)
	bobWallet := readWallet(t, rawDB, "u-bob", dbo4wallet.EUR)
	assert.Equal(t, 0, bobWallet.PromoAmount)
	assert.Empty(t, bobWallet.Promos)

	// ExpiresDays == 0 yields a credit with no expiry (ExpiresAt == nil).
	noExpID, noExpPin := createGiftedInvite(t, svc, "u-host", 1, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 500,
		ExpiresDays: 0,
	})
	_, err = svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-bob"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: noExpID, Pin: noExpPin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	bobWallet = readWallet(t, rawDB, "u-bob", dbo4wallet.EUR)
	require.Len(t, bobWallet.Promos, 1)
	assert.Nil(t, bobWallet.Promos[0].ExpiresAt)
	assert.Equal(t, 500, bobWallet.PromoAmount)
}

// AC4: A gifted Limit: 3 invite grants three different users one credit each; a fourth is refused.
func TestInviteGiftE2E_LimitThree(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	t.Cleanup(func() { facade4invitus.SetInviteGiftGranter(nil) })

	users := []string{"u-1", "u-2", "u-3", "u-4"}
	for _, u := range users {
		seedUser(t, rawDB, u)
	}

	inviteID, pin := createGiftedInvite(t, svc, "u-host", 3, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1000,
		ExpiresDays: 30,
	})

	for i, u := range users[:3] {
		res, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), u), facade4invitus.ClaimInviteRequest{
			InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
			Operation:     facade4invitus.InviteClaimOperationAccept,
		})
		require.NoError(t, err, u)
		assert.Equal(t, i+1, res.Data.AcceptedCount)
		w := readWallet(t, rawDB, u, dbo4wallet.EUR)
		assert.Equal(t, 1000, w.PromoAmount)
		assert.Len(t, w.Promos, 1)
	}

	_, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-4"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, facade4invitus.ErrInviteLimitReached)
	w4 := readWallet(t, rawDB, "u-4", dbo4wallet.EUR)
	assert.Equal(t, 0, w4.PromoAmount)
	assert.Empty(t, w4.Promos)
}

// AC5 & AC8: A repeat accept grants nothing more; on a gifted (always limited)
// invite a decline after acceptance is refused and the credit stays.
func TestInviteGiftE2E_RepeatAcceptAndDeclineAfterAccept(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	t.Cleanup(func() { facade4invitus.SetInviteGiftGranter(nil) })

	seedUser(t, rawDB, "u-alice")
	inviteID, pin := createGiftedInvite(t, svc, "u-host", 2, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
		ExpiresDays: 60,
	})
	aliceCtx := facade.NewContextWithUserID(t.Context(), "u-alice")
	claim := func(op facade4invitus.InviteClaimOperation) (facade4invitus.InviteEntry, error) {
		return svc.ClaimInvite(aliceCtx, facade4invitus.ClaimInviteRequest{
			InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
			Operation:     op,
		})
	}

	// First accept -> 1 credit.
	res, err := claim(facade4invitus.InviteClaimOperationAccept)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Data.AcceptedCount)
	assert.Equal(t, 1500, readWallet(t, rawDB, "u-alice", dbo4wallet.EUR).PromoAmount)

	// Repeat accept -> still 1 credit.
	res, err = claim(facade4invitus.InviteClaimOperationAccept)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Data.AcceptedCount)
	assert.Equal(t, 1500, readWallet(t, rawDB, "u-alice", dbo4wallet.EUR).PromoAmount)

	// Decline after accepting a limited invite is refused; the credit stays.
	_, err = claim(facade4invitus.InviteClaimOperationDecline)
	require.ErrorIs(t, err, facade4invitus.ErrInviteAlreadyAccepted)
	w := readWallet(t, rawDB, "u-alice", dbo4wallet.EUR)
	assert.Equal(t, 1500, w.PromoAmount)
	assert.Len(t, w.Promos, 1)
}

// AC7 (Fable r1 m3): a failure AFTER the wallet wrote (the referral write
// fails) rolls back everything: no credit, no idempotency record, invite unchanged.
func TestInviteGiftE2E_FailureAfterWalletWritesRollsBack(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	boom := errors.New("referral write failed")
	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	facade4invitus.SetJoinInviteReferralHook(func(context.Context, dal.ReadSession, dbo4invitus.InviteDbo, string, time.Time) (facade4invitus.JoinInviteReferralWriter, error) {
		return func(context.Context, dal.ReadwriteTransaction) error { return boom }, nil
	})
	t.Cleanup(func() {
		facade4invitus.SetInviteGiftGranter(nil)
		facade4invitus.SetJoinInviteReferralHook(nil)
	})

	seedUser(t, rawDB, "u-carol")
	inviteID, pin := createGiftedInvite(t, svc, "u-host", 1, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
	})
	_, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-carol"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, boom)

	w := readWallet(t, rawDB, "u-carol", dbo4wallet.EUR)
	assert.Zero(t, w.PromoAmount)
	assert.Empty(t, w.Promos)
	stored := facade4invitus.NewInviteEntry(inviteID)
	require.NoError(t, rawDB.Get(t.Context(), stored.Record))
	assert.Empty(t, stored.Data.AcceptedByUserIDs)

	// With the referral write fixed, the same user can now accept and is
	// granted: proving no idempotency record survived the failed attempt.
	facade4invitus.SetJoinInviteReferralHook(nil)
	_, err = svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-carol"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, 1500, readWallet(t, rawDB, "u-carol", dbo4wallet.EUR).PromoAmount)
}

// AC7: Real wallet error (ErrPromoCreditsFull) aborts the claim and leaves the invite unchanged.
func TestInviteGiftE2E_WalletFullAbortsClaim(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	facade4invitus.SetInviteGiftGranter(facade4wallet.GrantInviteGiftTx)
	t.Cleanup(func() { facade4invitus.SetInviteGiftGranter(nil) })

	seedUser(t, rawDB, "u-full")
	now := dbo4wallet.CanonicalTime(time.Now().UTC())
	promos := make([]dbo4wallet.PromoCredit, dbo4wallet.MaxPromoCreditsPerCurrency)
	for i := range promos {
		promos[i] = dbo4wallet.PromoCredit{
			ID:        fmt.Sprintf("pre-%02d", i),
			Amount:    100,
			Remaining: 100,
			Currency:  dbo4wallet.EUR,
			Source:    dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
			GrantedAt: now,
		}
	}
	require.NoError(t, rawDB.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry("u-full")
		return tx.Update(ctx, u.Record.Key(), []update.Update{
			update.ByFieldPath([]string{"wallet", "committedme:EUR"}, dbo4wallet.WalletItem{
				PromoAmount: 100 * dbo4wallet.MaxPromoCreditsPerCurrency,
				Promos:      promos,
			}),
		})
	}))

	inviteID, pin := createGiftedInvite(t, svc, "u-host", 1, &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
		ExpiresDays: 90,
	})

	_, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-full"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: inviteID, Pin: pin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, facade4wallet.ErrPromoCreditsFull), "got err=%v", err)

	stored := facade4invitus.NewInviteEntry(inviteID)
	require.NoError(t, rawDB.Get(t.Context(), stored.Record))
	assert.Equal(t, 0, stored.Data.AcceptedCount)
	assert.Empty(t, stored.Data.AcceptedByUserIDs)

	w := readWallet(t, rawDB, "u-full", dbo4wallet.EUR)
	assert.Len(t, w.Promos, dbo4wallet.MaxPromoCreditsPerCurrency)
}

// AC6: E2E check with no granter installed.
func TestInviteGiftE2E_NoGranterInstalled(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: t}
	svc := facade4invitus.NewService(strictDB)

	facade4invitus.SetInviteGiftGranter(nil)
	t.Cleanup(func() { facade4invitus.SetInviteGiftGranter(nil) })

	seedUser(t, rawDB, "u-alice")
	giftedID, giftedPin := createGiftedInvite(t, svc, "u-host", 1, &dbo4invitus.InviteGift{
		Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 1500,
	})
	plainID, plainPin := createGiftedInvite(t, svc, "u-host", 1, nil)

	_, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-alice"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: giftedID, Pin: giftedPin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, facade4invitus.ErrInviteGiftGranterNotInstalled)

	stored := facade4invitus.NewInviteEntry(giftedID)
	require.NoError(t, rawDB.Get(t.Context(), stored.Record))
	assert.Zero(t, stored.Data.AcceptedCount)
	assert.Empty(t, readWallet(t, rawDB, "u-alice", dbo4wallet.EUR).Promos)

	res, err := svc.ClaimInvite(facade.NewContextWithUserID(t.Context(), "u-alice"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: plainID, Pin: plainPin},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Data.AcceptedCount)
}

// Sanity-check that strictFirestoreTxDB actually rejects a read-after-write.
func TestStrictFirestoreTx_CatchesReadAfterWrite(t *testing.T) {
	rawDB := sneatcoretesting.NewMemoryDB()
	seedUser(t, rawDB, "u-probe")
	dummyT := new(testing.T)
	strictDB := &strictFirestoreTxDB{DB: rawDB, t: dummyT}

	err := strictDB.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry("u-probe")
		if err := tx.Update(ctx, u.Key, []update.Update{update.ByFieldName("timestamp", time.Now().UTC())}); err != nil {
			return err
		}
		return tx.Get(ctx, u.Record)
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read Get")
}
