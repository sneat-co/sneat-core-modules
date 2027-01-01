package facade4invitus

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/iotest"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// codeBytes are entropy that rand.Int turns into a code of this one letter.
func codeBytes(letter byte) []byte { return bytes.Repeat([]byte{letter}, dbo4invitus.AccessCodeLength) }

func withMassCodeEntropy(t *testing.T, entropy []byte) {
	t.Helper()
	previous := massCodeEntropy
	t.Cleanup(func() { massCodeEntropy = previous })
	massCodeEntropy = bytes.NewReader(entropy)
}

func spacelessMassInvite() CreateMassInviteRequest {
	invite := validMassInvite("")
	invite.SpaceID, invite.Roles = "", nil
	return CreateMassInviteRequest{Invite: invite}
}

func TestCreateMassInviteMakesARandomCode(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seen := map[string]bool{}
	for range 50 {
		response, err := NewService(db).CreateMassInvite(testUserCtx("inviter-uid"), spacelessMassInvite(), remoteClientInfo)
		require.NoError(t, err)
		require.Regexp(t, `^[`+dbo4invitus.RoomCodeLetters+`]{9}$`, response.Invite.ID)
		require.False(t, seen[response.Invite.ID])
		seen[response.Invite.ID] = true
		stored, err := GetPersonalInviteByID(context.Background(), db, response.Invite.ID)
		require.NoError(t, err)
		require.Equal(t, "1234", stored.Data.Pin)
	}
}

// A taken code means the next one. The invite that has it stays as it is.
func TestCreateMassInviteTriesTheNextCode(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	withMassCodeEntropy(t, bytes.Join([][]byte{codeBytes(0), codeBytes(0), codeBytes(1)}, nil))
	service, ctx := NewService(db), testUserCtx("inviter-uid")
	first, err := service.CreateMassInvite(ctx, spacelessMassInvite(), remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, "222222222", first.Invite.ID)
	other := spacelessMassInvite()
	other.Invite.Pin = "9999"
	second, err := service.CreateMassInvite(ctx, other, remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, "333333333", second.Invite.ID)
	stored, err := GetPersonalInviteByID(ctx, db, first.Invite.ID)
	require.NoError(t, err)
	require.Equal(t, "1234", stored.Data.Pin)

	withMassCodeEntropy(t, bytes.Repeat(codeBytes(0), massCodeTries))
	_, err = service.CreateMassInvite(ctx, other, remoteClientInfo)
	require.ErrorContains(t, err, "no free invite code")
}

type failingMassTx struct {
	dal.ReadwriteTransaction
	get, insert error
}

func (tx failingMassTx) Get(_ context.Context, r record.Record) error {
	if tx.get != nil {
		return tx.get
	}
	return dal.NewErrNotFoundByKey(r.Key(), nil)
}

func (tx failingMassTx) Insert(context.Context, record.Record, ...dal.InsertOption) error {
	return tx.insert
}

func TestCreateMassInviteTxFailures(t *testing.T) {
	broken := errors.New("broken")
	for name, tx := range map[string]failingMassTx{"read": {get: broken}, "write": {insert: broken}} {
		response, err := createMassInviteTx(context.Background(), tx, spacelessMassInvite())
		require.ErrorIs(t, err, broken, name)
		require.Empty(t, response.Invite.ID, name)
	}
	previous := massCodeEntropy
	t.Cleanup(func() { massCodeEntropy = previous })
	massCodeEntropy = iotest.ErrReader(broken)
	_, err := createMassInviteTx(context.Background(), failingMassTx{}, spacelessMassInvite())
	require.ErrorIs(t, err, broken)
}
