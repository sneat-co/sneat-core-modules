package facade4invitus

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func reservedInviteFixture(t *testing.T) (facade.ContextWithUser, *Service, string, CreateMassInviteRequest) {
	t.Helper()
	ctx := facade.NewContextWithUserID(context.Background(), "inviter-uid")
	s := NewService(sneatcoretesting.NewMemoryDB())
	id, err := NewMassInviteID()
	if err != nil {
		t.Fatal(err)
	}
	request := CreateMassInviteRequest{Invite: spacelessInvite()}
	request.Invite.TargetIDs = []string{"commitment-1", "assignment-1", "terms-v1:accept", "tv:1"}
	request.Invite.Expires = time.Date(2027, 1, 10, 12, 0, 0, 123456000, time.UTC)
	return ctx, s, id, request
}

func TestReservedInviteIDsUseOpaque192BitShortCapability(t *testing.T) {
	seen := map[string]bool{}
	for range 20 {
		id, err := NewMassInviteID()
		if err != nil || !validReservedMassInviteID(id) || seen[id] {
			t.Fatal(id, err)
		}
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "mi_"))
		if err != nil || len(decoded) != 24 || len(id) > 39 {
			t.Fatal("wrong callback-safe entropy size", id, err)
		}
		seen[id] = true
	}
	if id, err := massInviteID(bytes.NewReader(make([]byte, 23))); err == nil || id != "" {
		t.Fatal("entropy failure yielded a capability", id, err)
	}
}

func TestReservedInviteReplayKeepsOriginalLifecyclePinAndMetadata(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	first, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	if err != nil {
		t.Fatal(err)
	}
	stored := first.Invite
	stored.Data.Status = dbo4invitus.InviteStatusRevoked
	stored.Data.Revoked = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	stored.Data.AcceptedByUserIDs = []string{"previous-recipient"}
	stored.Data.AcceptedCount = 1
	stored.Data.Attempts = 4
	stored.Data.MessageID = "original-delivery"
	if err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, stored.Record) }); err != nil {
		t.Fatal(err)
	}
	baseline := NewMassInviteEntry(id)
	if err := s.db.Get(ctx, baseline.Record); err != nil {
		t.Fatal(err)
	}
	before := *baseline.Data
	request.Invite.Pin = "5678"
	request.Invite.CreatedAt = request.Invite.CreatedAt.Add(time.Hour)
	request.Invite.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "untrusted-client"}
	replay, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	if err != nil || replay.Invite.ID != id || !reflect.DeepEqual(before, *replay.Invite.Data) {
		t.Fatal("replay renewed or changed original envelope", replay, err)
	}
	loaded := NewMassInviteEntry(id)
	if err := s.db.Get(ctx, loaded.Record); err != nil || !reflect.DeepEqual(before, *loaded.Data) {
		t.Fatal("replay wrote the stored envelope", err)
	}
}

func TestReservedInviteUntargetedOptionalArraysSurviveStorageOmission(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	request.Invite.TargetType = ""
	request.Invite.TargetIDs = []string{}
	request.Invite.Roles = []string{}
	if _, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo); err != nil {
		t.Fatal(err)
	}
	request.Invite.TargetIDs = nil
	request.Invite.Roles = nil
	if response, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo); err != nil || response.Invite.ID != id {
		t.Fatal("omitted optional arrays changed identity", response, err)
	}
}

func TestReservedInviteReplayAfterInlineDeliveryPreservesProviderMessage(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	if _, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetInviteStatus(ctx, id, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("telegram-inline-message")); err != nil {
		t.Fatal(err)
	}
	before := NewMassInviteEntry(id)
	if err := s.db.Get(ctx, before.Record); err != nil {
		t.Fatal(err)
	}
	replay, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	if err != nil || replay.Invite.ID != id || !reflect.DeepEqual(before.Data, replay.Invite.Data) {
		t.Fatal("provider delivery metadata blocked or changed exact recovery", replay, err)
	}
}

func TestReservedInviteRejectsChangedAuthorityAndRecipientBindings(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	first, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	if err != nil {
		t.Fatal(err)
	}
	baseline := NewMassInviteEntry(first.Invite.ID)
	if err := s.db.Get(ctx, baseline.Record); err != nil {
		t.Fatal(err)
	}
	before := *baseline.Data
	for name, mutate := range map[string]func(*dbo4invitus.InviteDbo){
		"target": func(v *dbo4invitus.InviteDbo) {
			v.TargetIDs = []string{"different-goal", "assignment-1", "terms-v1:accept", "tv:1"}
		},
		"purpose": func(v *dbo4invitus.InviteDbo) {
			v.TargetIDs = []string{"commitment-1", "assignment-1", "terms-v1:vote", "tv:1"}
		},
		"terms version": func(v *dbo4invitus.InviteDbo) {
			v.TargetIDs = []string{"commitment-1", "assignment-1", "terms-v1:accept", "tv:2"}
		},
		"expiry":    func(v *dbo4invitus.InviteDbo) { v.Expires = v.Expires.Add(time.Hour) },
		"channel":   func(v *dbo4invitus.InviteDbo) { v.Channel = "email"; v.Address = "to@example.com" },
		"limit":     func(v *dbo4invitus.InviteDbo) { v.Limit = 2 },
		"roles":     func(v *dbo4invitus.InviteDbo) { v.Roles = []string{"contributor"} },
		"recipient": func(v *dbo4invitus.InviteDbo) { v.ToUserID = "another-recipient" },
		"address":   func(v *dbo4invitus.InviteDbo) { v.Address = "new@example.com" },
		"gate":      func(v *dbo4invitus.InviteDbo) { v.Gate = "another.product" },
		"message":   func(v *dbo4invitus.InviteDbo) { v.Message = "Changed agreement" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := request
			mutate(&changed.Invite)
			if response, err := s.CreateMassInviteWithID(ctx, id, changed, remoteClientInfo); !errors.Is(err, ErrReservedInviteConflict) || response.Invite.ID != "" {
				t.Fatal("changed binding accepted", response, err)
			}
			loaded := NewMassInviteEntry(id)
			if err := s.db.Get(ctx, loaded.Record); err != nil || !reflect.DeepEqual(before, *loaded.Data) {
				t.Fatal("conflict changed original record", err)
			}
		})
	}
	if response, err := s.CreateMassInviteWithID(facade.NewContextWithUserID(ctx, "different-owner"), id, request, remoteClientInfo); !errors.Is(err, ErrReservedInviteConflict) || response.Invite.ID != "" {
		t.Fatal("another owner occupied an existing ID", response, err)
	}
}

func TestReservedInviteStillUsesCurrentMembershipRoleAndProductGates(t *testing.T) {
	for _, mode := range []string{"allowed", "foreign-space", "missing-member", "role-escalation", "product-gated", "revoked-membership"} {
		t.Run(mode, func(t *testing.T) {
			ctx, _, id, _ := reservedInviteFixture(t)
			access := &massInviteAccess{db: sneatcoretesting.NewMemoryDB(), spaceID: coretypes.SpaceID("space1"), callerUID: "inviter-uid", callerRoles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember}}
			s := newMassInviteService(access)
			request := CreateMassInviteRequest{Invite: validMassInvite("space1")}
			request.Invite.MemberRole = const4contactus.SpaceMemberRoleCustomer
			if mode == "revoked-membership" {
				if _, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "foreign-space":
				request.Invite.SpaceID = "foreign"
			case "missing-member", "revoked-membership":
				access.callerUID = ""
			case "role-escalation":
				request.Invite.MemberRole = const4contactus.SpaceMemberRoleOwner
			case "product-gated":
				access.spaceInviteGate = "datatug.project_join"
			}
			response, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
			if mode == "allowed" {
				if err != nil || response.Invite.ID != id {
					t.Fatal(response, err)
				}
			} else if err == nil || response.Invite.ID != "" {
				t.Fatal("reserved ID bypassed current authority", response, err)
			}
		})
	}
}

type reservedInviteFaultDB struct {
	dal.DB
	getErr, insertErr error
	lose              bool
}
type reservedInviteFaultTx struct {
	dal.ReadwriteTransaction
	parent *reservedInviteFaultDB
}

func (db *reservedInviteFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	err := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, &reservedInviteFaultTx{ReadwriteTransaction: tx, parent: db})
	}, options...)
	if err == nil && db.lose {
		db.lose = false
		return errors.New("committed reply lost")
	}
	return err
}
func (tx *reservedInviteFaultTx) Get(ctx context.Context, r record.Record) error {
	if tx.parent.getErr != nil {
		return tx.parent.getErr
	}
	return tx.ReadwriteTransaction.Get(ctx, r)
}
func (tx *reservedInviteFaultTx) Insert(ctx context.Context, r record.Record, options ...dal.InsertOption) error {
	if tx.parent.insertErr != nil {
		return tx.parent.insertErr
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, options...)
}

func TestReservedInviteLostReplyAndConcurrentMintReuseOneEnvelope(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	fault := &reservedInviteFaultDB{DB: s.db, lose: true}
	s.db = fault
	if response, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo); err == nil || response.Invite.ID != "" {
		t.Fatal("unknown result was confirmed", response, err)
	}
	// Two independent caller retries must adopt the original committed token.
	var wait sync.WaitGroup
	errs := make([]error, 2)
	ids := make([]string, 2)
	for i := range 2 {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			r, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
			ids[i], errs[i] = r.Invite.ID, err
		}(i)
	}
	wait.Wait()
	if errs[0] != nil || errs[1] != nil || ids[0] != id || ids[1] != id {
		t.Fatal("mint retries diverged", ids, errs)
	}
	for _, kind := range []string{"read", "insert"} {
		broken := &reservedInviteFaultDB{DB: sneatcoretesting.NewMemoryDB()}
		if kind == "read" {
			broken.getErr = errInjected
		} else {
			broken.insertErr = errInjected
		}
		if response, err := NewService(broken).CreateMassInviteWithID(ctx, id, request, remoteClientInfo); !errors.Is(err, errInjected) || response.Invite.ID != "" {
			t.Fatal("storage failure acknowledged", kind, response, err)
		}
	}
}

func TestReservedInviteRejectsInvalidIDsInputsAndMissingContext(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	for _, invalid := range []string{"", id[3:], "mi_" + strings.Repeat("!", 32), "mi_" + strings.Repeat("a", 31), strings.Repeat("x", 128)} {
		if response, err := s.CreateMassInviteWithID(ctx, invalid, request, remoteClientInfo); err == nil || response.Invite.ID != "" {
			t.Fatal("invalid reserved ID accepted", response, err)
		}
	}
	terminal := request
	terminal.Invite.Status = dbo4invitus.InviteStatusAccepted
	if _, err := s.CreateMassInviteWithID(ctx, id, terminal, remoteClientInfo); err == nil {
		t.Fatal("terminal creation input accepted")
	}
	if _, err := s.CreateMassInviteWithID(testUserCtx(""), id, request, remoteClientInfo); err == nil {
		t.Fatal("anonymous mint accepted")
	}
	if _, err := CreateMassInviteWithID(testUserCtxWithDBErr("inviter-uid"), id, request, remoteClientInfo); err == nil {
		t.Fatal("missing context DB accepted")
	}
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), s.db), "inviter-uid")
	response, err := CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	if err != nil || response.Invite.ID != id {
		t.Fatal("context-bound API did not use same guarded service", response, err)
	}
}

// Clocks of servers have nanoseconds, a stored time has microseconds. Each way to
// make an invite cuts the expiry, so a repeated request stays the same one.
func TestMassInviteExpiryIsCutToMicroseconds(t *testing.T) {
	for name, create := range map[string]func(s *Service, ctx facade.ContextWithUser, id string, request CreateMassInviteRequest) (CreateInviteResponse, error){
		"random": func(s *Service, ctx facade.ContextWithUser, _ string, request CreateMassInviteRequest) (CreateInviteResponse, error) {
			return s.CreateMassInvite(ctx, request, remoteClientInfo)
		},
		"reserved": func(s *Service, ctx facade.ContextWithUser, id string, request CreateMassInviteRequest) (CreateInviteResponse, error) {
			return s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
		},
		"once": func(s *Service, ctx facade.ContextWithUser, id string, request CreateMassInviteRequest) (CreateInviteResponse, error) {
			codes := InviteCodes{Rule: dbo4invitus.CodeRule{PIN: dbo4invitus.PINRequired, Length: dbo4invitus.LongInviteIDLength}, Max: 1, Of: func(int, int) string { return id }}
			return CreateMassInviteOnce(facade.NewContextWithUserID(facade.WithSneatDB(ctx, s.db), "inviter-uid"), codes, request, remoteClientInfo)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, s, id, request := reservedInviteFixture(t)
			want := request.Invite.Expires
			for _, extra := range []time.Duration{1, 999} {
				request.Invite.Expires = want.Add(extra)
				got, err := create(s, ctx, id, request)
				if err != nil {
					t.Fatal(extra, err)
				}
				if !got.Invite.Data.Expires.Equal(want) {
					t.Errorf("%d ns: expires %v, want %v", extra, got.Invite.Data.Expires, want)
				}
			}
		})
	}
}
