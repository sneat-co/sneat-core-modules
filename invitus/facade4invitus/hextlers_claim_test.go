package facade4invitus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestHextlersMalformedCodeRejectedBeforeStorage(t *testing.T) {
	ctx := context.Background()
	valid := hextlersInviteReq().Code
	for _, code := range []string{valid[:10] + "\n" + valid[11:], valid[:10] + "\r" + valid[11:], valid + "\n", valid[:34] + "="} {
		req := hextlersInviteReq()
		req.Code = code
		_, err := (HextlersHostingInvites{}).Issue(ctx, nil, req)
		require.ErrorIs(t, err, c.ErrBadHextlersHostingInvite)
		_, err = (HextlersHostingInvites{}).Read(ctx, nil, code)
		require.ErrorIs(t, err, record.ErrRecordNotFound)
	}
}

type hextlersClaimFixture struct {
	ctx               context.Context
	db                dal.DB
	ownerErr, readErr error
	updatedAt, readAt time.Time
	issue             c.HextlersHostingInviteIssue
	port              HextlersHostingClaims
	id                c.HextlersClaimIdentity
	ref               c.HextlersClaimRef
	window            c.HextlersClaimWindow
}

func newHextlersClaimFixture(t *testing.T, request c.HextlersHostingInviteIssue) *hextlersClaimFixture {
	t.Helper()
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	return issueHextlersClaimFixture(t, ctx, db, request)
}

func issueHextlersClaimFixture(t *testing.T, ctx context.Context, db dal.DB, request c.HextlersHostingInviteIssue) *hextlersClaimFixture {
	t.Helper()
	_, err := testIssueHostingInvite(ctx, db, request)
	require.NoError(t, err)
	at := request.CreatedAt.Add(time.Minute)
	f := &hextlersClaimFixture{ctx: ctx, db: db, issue: request, updatedAt: request.CreatedAt, readAt: at}
	f.id = c.HextlersClaimIdentity{UID: "test-recipient", Space: "test_personal", VerifiedEmail: "Sam+tag@XN--BCHER-KVA.EXAMPLE", ObservedAt: at, IdentityUntil: at.Add(time.Hour)}
	f.window = c.HextlersClaimWindow{SnapshotAt: at, PaidUntil: at.AddDate(0, 0, 4), EarlierUntil: at.AddDate(0, 0, 6)}
	f.port = HextlersHostingClaims{
		Environment: "test",
		VerifyOwner: func(context.Context, dal.ReadTransaction, string, string) error { return f.ownerErr },
		ReadSnapshot: func(ctx context.Context, tx dal.Getter, r record.Record) (time.Time, time.Time, error) {
			if f.readErr != nil {
				return time.Time{}, time.Time{}, f.readErr
			}
			return f.updatedAt, f.readAt, tx.Get(ctx, r)
		},
	}
	f.bind(t)
	return f
}

func (f *hextlersClaimFixture) bind(t *testing.T) {
	t.Helper()
	hash, err := c.HextlersClaimAttemptHash(f.issue, f.id, f.window)
	require.NoError(t, err)
	f.ref = c.HextlersClaimRef{AttemptHash: hash, UID: f.id.UID, Space: f.id.Space}
}

func (f *hextlersClaimFixture) write(fn dal.RWTxWorker) error {
	return f.db.RunReadwriteTransaction(f.ctx, fn)
}

func (f *hextlersClaimFixture) stage(ctx context.Context, tx dal.ReadwriteTransaction) (c.HextlersClaimWrite, error) {
	return f.port.PrepareReservation(ctx, tx, f.issue.Code, f.id, f.ref.AttemptHash, f.window)
}

func (f *hextlersClaimFixture) reserve(t *testing.T, committedAt time.Time) {
	t.Helper()
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err := f.stage(ctx, tx)
		require.NoError(t, err)
		return w(ctx)
	}))
	f.updatedAt, f.readAt = committedAt, committedAt.Add(time.Second)
}

func (f *hextlersClaimFixture) inspect() (state c.HextlersClaimState, err error) {
	err = f.db.RunReadonlyTransaction(f.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		state, err = f.port.Inspect(ctx, tx, f.issue.Code, f.ref)
		return err
	})
	return
}

func (f *hextlersClaimFixture) recover(id c.HextlersClaimIdentity) (state c.HextlersClaimState, err error) {
	err = f.db.RunReadonlyTransaction(f.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		state, err = f.port.Recover(ctx, tx, f.issue.Code, id)
		return err
	})
	return
}

// specscore:verifies https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#ac:hextlers-claim-recovery
func TestHextlersClaimFinalizesOriginalProofAfterExpiryAndRecoversLostReply(t *testing.T) {
	issue := hextlersInviteReq()
	issue.Days = 120
	f := newHextlersClaimFixture(t, issue)
	committedAt := f.readAt.Add(time.Microsecond)
	f.reserve(t, committedAt)
	pending, err := f.recover(f.id)
	require.NoError(t, err)
	require.Equal(t, f.ref, pending.HextlersClaimRef)
	require.Equal(t, committedAt, pending.CommittedAt)
	require.Zero(t, pending.From)
	require.Zero(t, pending.Until)
	encoded, err := json.Marshal(pending)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(encoded))
	require.Equal(t, "{private}", fmt.Sprintf("%+v", pending))
	var input c.HextlersClaimState
	require.ErrorIs(t, json.Unmarshal([]byte(`{}`), &input), c.ErrHextlersClaimDenied)

	f.readAt = f.issue.Expires.AddDate(0, 0, 12)
	_, err = f.recover(f.id)
	require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, pending)
		return err
	}), c.ErrHextlersClaimUncertain, "no release of a timely attempt")

	companion := func() record.Record {
		return record.NewRecordWithData(record.NewKeyWithID("syntheticCoverage", "other-module"), new(map[string]any))
	}
	rollback := errors.New("synthetic rollback")
	commitFault := &reservedInviteFaultDB{DB: f.db, lose: true}
	var staged c.HextlersClaimState
	finalize := func(ctx context.Context, tx dal.ReadwriteTransaction, expected c.HextlersClaimState) error {
		var w c.HextlersClaimWrite
		staged, w, err = f.port.PrepareFinalize(ctx, tx, f.issue.Code, expected)
		require.NoError(t, err)
		require.Equal(t, f.issue.FromUserID, staged.Issuer)
		require.Len(t, staged.InviteRef, 64)
		require.Equal(t, f.window.EarlierUntil, staged.From)
		require.Equal(t, staged.From.AddDate(0, 0, f.issue.Days), staged.Until)
		require.Equal(t, pending.CommittedAt, staged.CommittedAt)
		product := companion()
		require.True(t, record.IsNotFound(tx.Get(ctx, product)), "all reads precede both writes")
		require.NoError(t, w(ctx))
		require.ErrorIs(t, w(ctx), c.ErrHextlersClaimUncertain)
		*product.Data().(*map[string]any) = map[string]any{"until": staged.Until, "inviteRef": staged.InviteRef}
		return tx.Set(ctx, product)
	}
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		require.NoError(t, finalize(ctx, tx, pending))
		return rollback
	}), rollback)
	unchanged, err := f.inspect()
	require.NoError(t, err)
	require.Equal(t, pending, unchanged)
	require.True(t, record.IsNotFound(f.db.Get(f.ctx, companion())))

	require.ErrorContains(t, commitFault.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return finalize(ctx, tx, staged)
	}), "committed reply lost")
	require.NoError(t, f.db.Get(f.ctx, companion()))
	f.updatedAt = f.readAt.Add(time.Microsecond)
	f.readAt = f.readAt.Add(time.Second)
	fresh := f.id
	fresh.ObservedAt, fresh.IdentityUntil = f.readAt, f.readAt.Add(time.Hour)
	receipt, err := f.recover(fresh)
	require.NoError(t, err)
	require.Equal(t, staged, receipt)
	// Finalize a distinct invitation on the same account and companion record.
	secondIssue := f.issue
	secondIssue.Code = c.HextlersHostingInviteCode([24]byte{0x82})
	secondIssue.CreatedAt, secondIssue.Expires = f.readAt, f.readAt.AddDate(0, 0, 60)
	secondIssue.Days = 12
	second := issueHextlersClaimFixture(t, f.ctx, f.db, secondIssue)
	second.window.EarlierUntil = receipt.Until
	second.bind(t)
	second.reserve(t, second.readAt.Add(time.Microsecond))
	secondPending, err := second.inspect()
	require.NoError(t, err)
	require.NoError(t, second.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		grant, w, err := second.port.PrepareFinalize(ctx, tx, second.issue.Code, secondPending)
		require.NoError(t, err)
		require.NotEqual(t, receipt.InviteRef, grant.InviteRef)
		require.Equal(t, receipt.Until, grant.From)
		require.Equal(t, receipt.Until.AddDate(0, 0, secondIssue.Days), grant.Until)
		product := companion()
		require.NoError(t, tx.Get(ctx, product))
		require.Equal(t, receipt.InviteRef, (*product.Data().(*map[string]any))["inviteRef"])
		require.NoError(t, w(ctx))
		*product.Data().(*map[string]any) = map[string]any{"until": grant.Until, "inviteRef": grant.InviteRef}
		return tx.Set(ctx, product)
	}))
	f.readAt = second.readAt.Add(time.Second)
	fresh.ObservedAt, fresh.IdentityUntil = f.readAt, f.readAt.Add(time.Hour)
	original, err := f.recover(fresh)
	require.NoError(t, err)
	require.Equal(t, receipt, original)
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		got, w, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, pending)
		require.Equal(t, staged, got)
		require.Nil(t, w)
		return err
	}))
	changedDates := receipt
	changedDates.Until = receipt.Until.Add(time.Second)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, changedDates)
		return err
	}), c.ErrHextlersClaimUncertain)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, receipt)
		return err
	}), c.ErrHextlersClaimDenied)

	for _, bad := range []c.HextlersClaimIdentity{
		{UID: "different-uid", Space: f.id.Space, VerifiedEmail: fresh.VerifiedEmail, ObservedAt: fresh.ObservedAt, IdentityUntil: fresh.IdentityUntil},
		{UID: f.id.UID, Space: "different_space", VerifiedEmail: fresh.VerifiedEmail, ObservedAt: fresh.ObservedAt, IdentityUntil: fresh.IdentityUntil},
		{UID: f.id.UID, Space: f.id.Space, VerifiedEmail: "sam+tag@bücher.example", ObservedAt: fresh.ObservedAt, IdentityUntil: fresh.IdentityUntil},
	} {
		private, err := f.recover(bad)
		require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
		require.Zero(t, private)
	}
}

// specscore:verifies https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#ac:hextlers-claim-refusal
func TestHextlersClaimRejectsWrongIdentityAndUnprovenOrFencedAttempts(t *testing.T) {
	f := newHextlersClaimFixture(t, hextlersInviteReq())
	for name, cfg := range map[string]func(*hextlersClaimFixture){
		"missing proof":       func(f *hextlersClaimFixture) { f.port.ReadSnapshot = nil },
		"missing owner check": func(f *hextlersClaimFixture) { f.port.VerifyOwner = nil },
		"live":                func(f *hextlersClaimFixture) { f.port.Environment = "live" },
		"unregistered":        func(f *hextlersClaimFixture) { f.ownerErr = errors.New("bad ownership") },
		"missing code":        func(f *hextlersClaimFixture) { f.issue.Code = c.HextlersHostingInviteCode([24]byte{22}) },
		"wrong email":         func(f *hextlersClaimFixture) { f.id.VerifiedEmail = "sam+tag@bücher.example" },
		"future observation":  func(f *hextlersClaimFixture) { f.id.ObservedAt = f.readAt.Add(time.Second) },
		"expired observation": func(f *hextlersClaimFixture) { f.id.IdentityUntil = f.readAt },
		"bad attempt":         func(f *hextlersClaimFixture) { f.ref.AttemptHash = "incomplete" },
	} {
		t.Run(name, func(t *testing.T) {
			copy := *f
			if name == "unregistered" {
				copy.port.VerifyOwner = func(context.Context, dal.ReadTransaction, string, string) error { return copy.ownerErr }
			}
			cfg(&copy)
			require.ErrorIs(t, copy.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := copy.stage(ctx, tx)
				require.Nil(t, w)
				return err
			}), c.ErrHextlersClaimDenied)
		})
	}
	f.window.SnapshotAt = f.readAt.Add(time.Second)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.stage(ctx, tx)
		return err
	}), c.ErrHextlersClaimUncertain)
	f.window.SnapshotAt = f.readAt
	f.reserve(t, f.readAt.Add(time.Microsecond))
	for _, uid := range []string{f.id.UID, "different-recipient"} {
		id := f.id
		id.UID = uid
		want := c.ErrHextlersClaimDenied
		if uid == f.id.UID {
			want = c.ErrHextlersClaimUncertain
		}
		require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := f.port.PrepareReservation(ctx, tx, f.issue.Code, id, f.ref.AttemptHash, f.window)
			return err
		}), want)
	}
	pending, err := f.inspect()
	require.NoError(t, err)
	changed := pending
	changed.Recipient = "other@example.test"
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, changed)
		return err
	}), c.ErrHextlersClaimUncertain)
	changed = pending
	changed.From = f.readAt.AddDate(0, 0, 365)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, changed)
		return err
	}), c.ErrHextlersClaimUncertain)

	f.updatedAt = f.readAt.Add(time.Second)
	_, err = f.inspect()
	require.ErrorIs(t, err, c.ErrHextlersClaimUncertain)
	f.updatedAt = f.issue.CreatedAt
	_, err = f.inspect()
	require.ErrorIs(t, err, c.ErrHextlersClaimUncertain)
	f.updatedAt, f.readAt = f.id.IdentityUntil, f.id.IdentityUntil.Add(time.Second)
	late, err := f.inspect()
	require.NoError(t, err)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, late)
		return err
	}), c.ErrHextlersClaimLate)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, pending)
		return err
	}), c.ErrHextlersClaimUncertain)
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, late)
		require.NoError(t, err)
		return w(ctx)
	}))
	gone, err := f.inspect()
	require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
	require.Zero(t, gone)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, late)
		return err
	}), c.ErrHextlersClaimDenied)
	f.readErr = errors.New("synthetic proof read failure")
	_, err = f.inspect()
	require.ErrorIs(t, err, f.readErr)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, late)
		return err
	}), f.readErr)
	_, err = f.recover(f.id)
	require.ErrorIs(t, err, f.readErr)

	f.readErr = nil
	corrupt := NewInviteEntry(f.issue.Code)
	require.NoError(t, f.db.Get(f.ctx, corrupt.Record))
	corrupt.Data.HostClaim = &dbo4invitus.HextlersClaim{UID: "test-recipient"}
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(corrupt.Key, &legacyInviteDbo{InviteDbo: *corrupt.Data}))
	}))
	_, err = f.inspect()
	require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
}

func TestHextlersClaimStageFaultsAndRange(t *testing.T) {
	req := hextlersInviteReq()
	req.CreatedAt = time.Date(9999, 12, 29, 23, 55, 0, 0, time.UTC)
	req.Expires = req.CreatedAt.Add(time.Hour)
	req.Days = 2
	f := newHextlersClaimFixture(t, req)
	f.window.PaidUntil, f.window.EarlierUntil = time.Time{}, time.Time{}
	f.bind(t)
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err := f.stage(ctx, tx)
		require.NoError(t, err)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, w(cancelled), context.Canceled)
		return nil
	}))
	f.reserve(t, req.CreatedAt.Add(10*time.Minute))
	overflow, err := f.inspect()
	require.NoError(t, err)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, overflow)
		return err
	}), c.ErrHextlersClaimRange)
	storeErr := errors.New("synthetic write failure with private data")
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fault := claimWriteFailureTx{ReadwriteTransaction: tx, err: storeErr}
		w, err := f.port.PrepareRelease(ctx, fault, f.issue.Code, overflow)
		require.NoError(t, err)
		return w(ctx)
	}), storeErr)
}

type claimWriteFailureTx struct {
	dal.ReadwriteTransaction
	err error
}

func (tx claimWriteFailureTx) Set(context.Context, record.Record) error {
	return tx.err
}

func TestHextlersHostingEntryRecognizesHostClaimAsPrivate(t *testing.T) {
	bad := dbo4invitus.InviteDbo{HostClaim: &dbo4invitus.HextlersClaim{}}
	require.True(t, isPrivateHostingInvite("legacy-id", &bad))
	require.Error(t, bad.Validate())
}

func TestHextlersClaimIssuerCanClaimWithVerifiedRecipientAddress(t *testing.T) {
	f := newHextlersClaimFixture(t, hextlersInviteReq())
	f.id.UID = f.issue.FromUserID
	f.bind(t)
	wrongEmail := f.id
	wrongEmail.VerifiedEmail = "other@example.test"
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := f.port.PrepareReservation(ctx, tx, f.issue.Code, wrongEmail, f.ref.AttemptHash, f.window)
		return err
	}), c.ErrHextlersClaimDenied)
	f.reserve(t, f.readAt.Add(time.Microsecond))
	pending, err := f.inspect()
	require.NoError(t, err)
	require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, w, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, pending)
		require.NoError(t, err)
		return w(ctx)
	}))
	accepted, err := f.recover(f.id)
	require.NoError(t, err)
	require.Equal(t, f.issue.FromUserID, accepted.UID)
	require.False(t, accepted.Until.IsZero())
}

// specscore:verifies https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#ac:hextlers-claim-refusal
func TestHextlersClaimRefusesChangedStoredProposalBeforeFirstRecovery(t *testing.T) {
	for name, mutate := range map[string]func(*dbo4invitus.InviteDbo){
		"duration":                func(v *dbo4invitus.InviteDbo) { v.GrantUnits++ },
		"missing paid horizon":    func(v *dbo4invitus.InviteDbo) { v.HostClaim.PaidUntil = time.Time{} },
		"missing earlier horizon": func(v *dbo4invitus.InviteDbo) { v.HostClaim.EarlierUntil = time.Time{} },
		"issuer":                  func(v *dbo4invitus.InviteDbo) { v.FromUserID = "other_issuer"; v.From.UserID = v.FromUserID },
		"recipient":               func(v *dbo4invitus.InviteDbo) { v.Address = "other@example.test" },
		"expiry":                  func(v *dbo4invitus.InviteDbo) { v.Expires = v.Expires.Add(time.Second) },
		"identity observation":    func(v *dbo4invitus.InviteDbo) { v.HostClaim.ObservedAt = v.HostClaim.ObservedAt.Add(-time.Second) },
		"identity deadline":       func(v *dbo4invitus.InviteDbo) { v.HostClaim.IdentityUntil = v.HostClaim.IdentityUntil.Add(time.Second) },
		"account":                 func(v *dbo4invitus.InviteDbo) { v.HostClaim.UID = "alternate_account" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newHextlersClaimFixture(t, hextlersInviteReq())
			f.reserve(t, f.readAt.Add(time.Microsecond))
			entry := NewInviteEntry(f.issue.Code)
			require.NoError(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				require.NoError(t, tx.Get(ctx, entry.Record))
				mutate(entry.Data)
				require.NoError(t, entry.Data.Validate(), "mutation still has a structurally valid shape")
				return tx.Set(ctx, entry.Record)
			}))
			f.updatedAt = f.updatedAt.Add(time.Microsecond)
			state, err := f.inspect()
			require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
			require.Zero(t, state)
			state, err = f.recover(f.id)
			require.ErrorIs(t, err, c.ErrHextlersClaimDenied)
			require.Zero(t, state)
			state.HextlersClaimRef = f.ref
			require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				got, w, err := f.port.PrepareFinalize(ctx, tx, f.issue.Code, state)
				require.Zero(t, got)
				require.Nil(t, w)
				return err
			}), c.ErrHextlersClaimDenied)
			require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := f.port.PrepareRelease(ctx, tx, f.issue.Code, state)
				require.Nil(t, w)
				return err
			}), c.ErrHextlersClaimDenied)
		})
	}
}

func TestHextlersClaimRefusesBoundInvalidSnapshot(t *testing.T) {
	f := newHextlersClaimFixture(t, hextlersInviteReq())
	f.window.SnapshotAt = f.id.ObservedAt.Add(-time.Second)
	f.bind(t)
	require.ErrorIs(t, f.write(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err := f.stage(ctx, tx)
		require.Nil(t, w)
		return err
	}), c.ErrHextlersClaimDenied)
}
