package facade4spaceus

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6IsolatedAccountPolicyAndRequestIDFailuresArePrewrite(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6guard")
	now := time.Now().UTC()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	holder := accountguard.NewHolder()
	p, err := sneatauth.NewReservedExternalUIDPolicy([]string{"alice"})
	require.NoError(t, err)
	require.NoError(t, holder.Install(p))
	svc := *h.svc
	svc.accountGuard = holder
	auth := *h.membershipAuth.(*PrivateMembershipProofAuthority)
	auth.cfg.AccountGuardHolder = holder
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := svc.readActiveUserInSession(ctx, tx, "alice")
		require.ErrorIs(t, err, c.ErrPrivateMembershipMerged)
		proof, err := auth.VerifyPrivateMembershipInSession(ctx, tx, c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "alice"})
		require.ErrorIs(t, err, c.ErrPrivateMembershipMerged)
		require.False(t, proof.IsVerifiedByCore())
		_, err = h.svc.readActiveUserInSession(ctx, tx, "")
		require.ErrorIs(t, err, c.ErrPrivateMembershipMerged)
		_, err = h.svc.readActiveUserInSession(ctx, tx, "missing")
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	failure := errors.New("r6 request ID mint failed")
	for _, bad := range []bool{false, true} {
		svc := *h.svc
		calls := 0
		svc.newID = func() (string, error) {
			calls++
			if bad {
				return "invalid/id", nil
			}
			return "", failure
		}
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContributorUID: "bob"})
			if bad {
				require.ErrorIs(t, err, facade.ErrBadRequest)
			} else {
				require.ErrorIs(t, err, failure)
			}
			require.Empty(t, out)
			require.Equal(t, 1, calls)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	// Private per-instance policy is immutable; refusing Alice did not modify the
	// canonical active account or install process-global policy.
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	require.NotEmpty(t, user.Data.AccountContinuityID)
}

func TestHistoryR6AuthenticatedMalformedCursorsNeverAuthorizeReads(t *testing.T) {
	svc, err := NewNativeHistoryService(NativeHistoryServiceConfig{CursorSecret: []byte("0123456789abcdef0123456789abcdef")})
	require.NoError(t, err)
	// Construct hostile wire inputs, not successful cursors or capability seals.
	// A valid MAC must still be followed by strict JSON and order-key validation.
	validFields := historyCursorPayload{SpaceID: "group_1", ViewerUID: "alice", AccountContinuityID: "0123456789abcdef0123456789abcdef", Purpose: "history", LineageID: "abcdef0123456789abcdef0123456789", AdmissionID: "ma"}
	raw, err := json.Marshal(validFields)
	require.NoError(t, err)
	for _, data := range [][]byte{[]byte("{"), raw} {
		mac := hmac.New(sha256.New, svc.cursorSecret)
		_, err = mac.Write(data)
		require.NoError(t, err)
		token := base64.RawURLEncoding.EncodeToString(data) + "." + hex.EncodeToString(mac.Sum(nil))
		out, err := svc.decodeCursor(token, "history", "group_1", validFields.LineageID, "alice", validFields.AccountContinuityID, "ma")
		require.Empty(t, out)
		if string(data) == "{" {
			require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
		} else {
			require.ErrorIs(t, err, facade.ErrBadRequest)
		}
	}
}
