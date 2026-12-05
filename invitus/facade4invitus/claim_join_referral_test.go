package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"go.uber.org/mock/gomock"
)

func groupInvite(acceptedBy ...string) InviteEntry {
	invite := NewMassInviteEntryWithDbo("mi_group", &dbo4invitus.InviteDbo{
		InviteBase:        dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
		Status:            dbo4invitus.InviteStatusSent,
		Pin:               "1234",
		FromUserID:        "inviter",
		TargetType:        dbo4invitus.TargetTypeCMGroup,
		TargetIDs:         []string{"g1", "inviter"},
		AcceptedByUserIDs: acceptedBy,
		AcceptedCount:     len(acceptedBy),
	})
	invite.Record = dalrecord.NewRecordWithData(NewInviteKey("mi_group"), invite.Data)
	return invite
}

func accept(op InviteClaimOperation) ClaimInviteRequest {
	return ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: "mi_group", Pin: "1234"}, Operation: op}
}

// steps records the order of hook, write and referral-write calls.
type steps []string

func (s *steps) hook(prepareErr, writeErr error) JoinInviteReferralHook {
	return func(_ context.Context, _ dal.ReadSession, invite dbo4invitus.InviteDbo, userID string, _ time.Time) (JoinInviteReferralWriter, error) {
		*s = append(*s, "prepare:"+invite.FromUserID+">"+userID)
		if prepareErr != nil {
			return nil, prepareErr
		}
		return func(context.Context, dal.ReadwriteTransaction) error {
			*s = append(*s, "referral")
			return writeErr
		}, nil
	}
}

func setTx(t *testing.T, s *steps, times int) dal.ReadwriteTransaction {
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Set(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, dalrecord.Record) error {
		*s = append(*s, "set")
		return nil
	}).Times(times)
	return tx
}

func TestClaimInviteTx_JoinInviteReferral_ReadsFirstWritesLast(t *testing.T) {
	var s steps
	SetJoinInviteReferralHook(s.hook(nil, nil))
	t.Cleanup(func() { SetJoinInviteReferralHook(nil) })
	if _, err := claimInviteTx(testUserCtx("newcomer"), setTx(t, &s, 1), time.Now(), "newcomer", "", groupInvite(), accept(InviteClaimOperationAccept)); err != nil {
		t.Fatal(err)
	}
	if len(s) != 3 || s[0] != "prepare:inviter>newcomer" || s[1] != "set" || s[2] != "referral" {
		t.Fatalf("want prepare, set, referral; got %v", s)
	}
}

func TestClaimInviteTx_JoinInviteReferral_OnlyOnFirstAcceptance(t *testing.T) {
	var s steps
	SetJoinInviteReferralHook(s.hook(nil, nil))
	t.Cleanup(func() { SetJoinInviteReferralHook(nil) })
	// A repeat acceptance writes nothing and tells the hook nothing.
	if _, err := claimInviteTx(testUserCtx("member"), setTx(t, &s, 0), time.Now(), "member", "", groupInvite("member"), accept(InviteClaimOperationAccept)); err != nil {
		t.Fatal(err)
	}
	// A decline is not a referral.
	if _, err := claimInviteTx(testUserCtx("newcomer"), setTx(t, &s, 1), time.Now(), "newcomer", "", groupInvite(), accept(InviteClaimOperationDecline)); err != nil {
		t.Fatal(err)
	}
	for _, step := range s {
		if step != "set" {
			t.Fatalf("the hook must not run: %v", s)
		}
	}
}

func TestClaimInviteTx_JoinInviteReferral_Failures(t *testing.T) {
	var s steps
	t.Cleanup(func() { SetJoinInviteReferralHook(nil) })
	SetJoinInviteReferralHook(s.hook(errors.New("read failed"), nil))
	if _, err := claimInviteTx(testUserCtx("newcomer"), setTx(t, &s, 0), time.Now(), "newcomer", "", groupInvite(), accept(InviteClaimOperationAccept)); err == nil {
		t.Fatal("a failed prepare must fail the claim before any write")
	}
	SetJoinInviteReferralHook(s.hook(nil, errors.New("write failed")))
	if _, err := claimInviteTx(testUserCtx("newcomer"), setTx(t, &s, 1), time.Now(), "newcomer", "", groupInvite(), accept(InviteClaimOperationAccept)); err == nil {
		t.Fatal("a failed referral write must fail the claim")
	}
}

func TestPrepareJoinInviteReferral_IgnoresReferralInvites(t *testing.T) {
	var s steps
	SetJoinInviteReferralHook(s.hook(nil, nil))
	t.Cleanup(func() { SetJoinInviteReferralHook(nil) })
	write, err := prepareJoinInviteReferral(context.Background(), nil, dbo4invitus.InviteDbo{TargetType: dbo4invitus.TargetTypeReferral}, "u", time.Now())
	if write != nil || err != nil || len(s) != 0 {
		t.Fatalf("a referral invite is never a join invite: %v %v %v", write != nil, err, s)
	}
}
