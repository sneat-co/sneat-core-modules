package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

var unifiedInviteTestNow = time.Date(2026, 7, 25, 10, 30, 0, 0, time.UTC)

type membershipAuthorizer struct {
	members map[string]map[string]bool
	err     error
}

func (a membershipAuthorizer) IsSpaceMember(
	_ context.Context,
	_ dal.ReadSession,
	spaceID, userID string,
) (bool, error) {
	if a.err != nil {
		return false, a.err
	}
	return a.members[spaceID][userID], nil
}

type targetLifecycleAuthorizer struct {
	err   error
	calls int
}

func (a *targetLifecycleAuthorizer) AuthorizeActiveInviteTarget(
	_ context.Context,
	reader dal.ReadSession,
	_ dbo4invitus.Target,
) error {
	a.calls++
	if reader == nil {
		return errors.New("target lifecycle authorizer received a nil read session")
	}
	if _, ok := reader.(dal.ReadwriteTransaction); !ok {
		return errors.New("target lifecycle authorizer was not called inside a read-write transaction")
	}
	return a.err
}

func userContext(userID string) facade.ContextWithUser {
	return facade.NewContextWithUserID(context.Background(), userID)
}

func newUnifiedInviteTestService(db dal.DB, memberUserIDs ...string) *Service {
	members := make(map[string]bool, len(memberUserIDs))
	for _, userID := range memberUserIDs {
		members[userID] = true
	}
	return NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) { return "invite-1", nil }),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": members},
		}),
		WithTargetLifecycleAuthorizer(&targetLifecycleAuthorizer{}),
	)
}

func happeningInviteCommand(kind dbo4invitus.InviteKind) CreateInviteCommand {
	command := CreateInviteCommand{
		OperationID: "create-event-invite-1",
		RequestID:   "request-create-1",
		Kind:        kind,
		Channel:     dbo4invitus.InviteChannel("telegram"),
		Target:      dbo4invitus.NewHappeningTarget("space-1", "happening-1"),
		Message:     "Join us",
	}
	if kind == dbo4invitus.InviteKindTargeted {
		command.ToUserID = "invitee-1"
	}
	return command
}

func createHappeningInvite(t *testing.T, service *Service, command CreateInviteCommand) CreateInviteResult {
	t.Helper()
	result, err := service.CreateInvite(userContext("host-1"), command)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	return result
}

func TestUnifiedInviteKeysUseSystemNamespace(t *testing.T) {
	t.Parallel()

	if got, want := NewUnifiedInviteKey("invite-1").String(), "ext/invitus/invites/invite-1"; got != want {
		t.Fatalf("invite key = %q, want %q", got, want)
	}
	if got, want := NewInviteResponseKey("response-1").String(), "ext/invitus/inviteResponses/response-1"; got != want {
		t.Fatalf("response key = %q, want %q", got, want)
	}
}

func TestUnifiedInviteCommandsValidate(t *testing.T) {
	t.Parallel()

	validCreate := happeningInviteCommand(dbo4invitus.InviteKindTargeted).normalized()
	validResponse := SubmitInviteResponseCommand{
		OperationID: "respond-1",
		RequestID:   "request-1",
		InviteID:    "invite-1",
		Status:      dbo4invitus.ResponseStatusYes,
		Adults:      1,
	}.normalized()
	tests := []struct {
		name     string
		validate func() error
	}{
		{
			name: "missing operation ID",
			validate: func() error {
				command := validCreate
				command.OperationID = ""
				return command.Validate()
			},
		},
		{
			name: "targeted invite missing recipient",
			validate: func() error {
				command := validCreate
				command.ToUserID = ""
				return command.Validate()
			},
		},
		{
			name: "open invite has recipient",
			validate: func() error {
				command := validCreate
				command.Kind = dbo4invitus.InviteKindOpen
				return command.Validate()
			},
		},
		{
			name: "response missing request ID",
			validate: func() error {
				command := validResponse
				command.RequestID = ""
				return command.Validate()
			},
		},
		{
			name: "no response has headcount",
			validate: func() error {
				command := validResponse
				command.Status = dbo4invitus.ResponseStatusNo
				return command.Validate()
			},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if err := test.validate(); err == nil {
				t.Fatal("Validate() unexpectedly succeeded")
			}
		})
	}
	if err := validCreate.Validate(); err != nil {
		t.Fatalf("valid create command: %v", err)
	}
	if err := validResponse.Validate(); err != nil {
		t.Fatalf("valid response command: %v", err)
	}
}

func TestServiceCreateInvite_RequiresSpaceMembership(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db)
	_, err := service.CreateInvite(userContext("not-a-member"), happeningInviteCommand(dbo4invitus.InviteKindOpen))
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateInvite error = %v, want ErrForbidden", err)
	}
	if _, err = service.getInvite(context.Background(), "invite-1"); !errors.Is(err, ErrInviteNotFound) {
		t.Fatalf("invite persisted after failed authorization: %v", err)
	}
}

func TestServiceCreateInvite_MembershipFailureIsFailClosed(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) { return "invite-1", nil }),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{err: errors.New("membership unavailable")}),
	)
	_, err := service.CreateInvite(userContext("host-1"), happeningInviteCommand(dbo4invitus.InviteKindOpen))
	if err == nil || !strings.Contains(err.Error(), "membership unavailable") {
		t.Fatalf("CreateInvite error = %v, want membership failure", err)
	}
}

func TestServiceHappeningTargetLifecycleIsFailClosedAndPrecedesReplay(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	activeLifecycle := &targetLifecycleAuthorizer{}
	activeService := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) { return "invite-1", nil }),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": {"host-1": true}},
		}),
		WithTargetLifecycleAuthorizer(activeLifecycle),
	)
	createCommand := happeningInviteCommand(dbo4invitus.InviteKindOpen)
	invite := createHappeningInvite(t, activeService, createCommand)
	responseCommand := SubmitInviteResponseCommand{
		OperationID: "respond-before-close",
		RequestID:   "request-before-close",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusYes,
		Adults:      1,
	}
	if _, err := activeService.SubmitInviteResponse(userContext("guest-1"), responseCommand); err != nil {
		t.Fatalf("SubmitInviteResponse before close: %v", err)
	}
	if activeLifecycle.calls != 2 {
		t.Fatalf("active target lifecycle calls = %d, want 2", activeLifecycle.calls)
	}

	closedLifecycle := &targetLifecycleAuthorizer{err: ErrInviteClosed}
	closedService := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) { return "unused", nil }),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": {"host-1": true}},
		}),
		WithTargetLifecycleAuthorizer(closedLifecycle),
	)
	if _, err := closedService.CreateInvite(userContext("host-1"), createCommand); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("CreateInvite replay after target close error = %v, want ErrInviteClosed", err)
	}
	if _, err := closedService.SubmitInviteResponse(userContext("guest-1"), responseCommand); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("SubmitInviteResponse replay after target close error = %v, want ErrInviteClosed", err)
	}
	if closedLifecycle.calls != 2 {
		t.Fatalf("closed target lifecycle calls = %d, want 2", closedLifecycle.calls)
	}
}

func TestServiceHappeningTargetLifecycleRequiresAuthorizer(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) { return "invite-1", nil }),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": {"host-1": true}},
		}),
	)
	if _, err := service.CreateInvite(
		userContext("host-1"),
		happeningInviteCommand(dbo4invitus.InviteKindOpen),
	); !errors.Is(err, ErrTargetLifecycleNotWired) {
		t.Fatalf("CreateInvite error = %v, want ErrTargetLifecycleNotWired", err)
	}
}

func TestServiceCreateInvite_OpenTelegramAndIdempotentRetry(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	generatorCalls := 0
	service := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) {
			generatorCalls++
			return "invite-1", nil
		}),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": {"host-1": true}},
		}),
		WithTargetLifecycleAuthorizer(&targetLifecycleAuthorizer{}),
	)
	command := happeningInviteCommand(dbo4invitus.InviteKindOpen)
	command.Limit = 5

	first := createHappeningInvite(t, service, command)
	if !first.Created || first.InviteID != "invite-1" {
		t.Fatalf("first result = %+v", first)
	}
	if first.Invite.Kind != dbo4invitus.InviteKindOpen ||
		first.Invite.Channel != "telegram" ||
		first.Invite.Target.HappeningID() != "happening-1" {
		t.Fatalf("created invite = %+v", first.Invite)
	}

	replay, err := service.CreateInvite(userContext("host-1"), command)
	if err != nil {
		t.Fatalf("CreateInvite retry: %v", err)
	}
	if replay.Created || replay.InviteID != first.InviteID {
		t.Fatalf("retry result = %+v", replay)
	}
	if generatorCalls != 1 {
		t.Fatalf("invite ID generator called %d times, want 1", generatorCalls)
	}

	conflict := command
	conflict.RequestID = "different-request"
	conflict.Message = "different payload"
	if _, err = service.CreateInvite(userContext("host-1"), conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("CreateInvite conflict error = %v, want ErrIdempotencyConflict", err)
	}
}

func TestServiceSubmitInviteResponse_TargetedAuthorizationAndRetry(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	invite := createHappeningInvite(t, service, happeningInviteCommand(dbo4invitus.InviteKindTargeted))
	command := SubmitInviteResponseCommand{
		OperationID: "respond-1",
		RequestID:   "respond-request-1",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusYes,
		Adults:      2,
		Children:    1,
	}

	if _, err := service.SubmitInviteResponse(userContext("someone-else"), command); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other user's response error = %v, want ErrForbidden", err)
	}
	first, err := service.SubmitInviteResponse(userContext("invitee-1"), command)
	if err != nil {
		t.Fatalf("SubmitInviteResponse: %v", err)
	}
	if !first.Created || !first.Changed || first.ResponseID == invite.InviteID {
		t.Fatalf("first response result = %+v", first)
	}

	replay, err := service.SubmitInviteResponse(userContext("invitee-1"), command)
	if err != nil {
		t.Fatalf("SubmitInviteResponse retry: %v", err)
	}
	if replay.Created || replay.Changed || replay.ResponseID != first.ResponseID {
		t.Fatalf("retry result = %+v", replay)
	}
	storedInvite, err := service.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if storedInvite.ResponseCount != 1 || storedInvite.Going != 1 ||
		storedInvite.Adults != 2 || storedInvite.Children != 1 {
		t.Fatalf("invite counters after retry = %+v", storedInvite)
	}
}

func TestServiceSubmitInviteResponse_ReplacesCanonicalResponseAndCounters(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	invite := createHappeningInvite(t, service, happeningInviteCommand(dbo4invitus.InviteKindOpen))

	yesCommand := SubmitInviteResponseCommand{
		OperationID: "respond-yes",
		RequestID:   "request-yes",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusYes,
		Adults:      2,
		Children:    1,
	}
	yes, err := service.SubmitInviteResponse(userContext("guest-1"), yesCommand)
	if err != nil {
		t.Fatalf("submit yes: %v", err)
	}
	maybe, err := service.SubmitInviteResponse(userContext("guest-1"), SubmitInviteResponseCommand{
		OperationID: "respond-maybe",
		RequestID:   "request-maybe",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusMaybe,
		Adults:      2,
		Children:    1,
		Comment:     "Still deciding",
	})
	if err != nil {
		t.Fatalf("replace with maybe: %v", err)
	}
	if maybe.Created || !maybe.Changed || maybe.ResponseID != yes.ResponseID {
		t.Fatalf("maybe result = %+v", maybe)
	}
	storedInvite, err := service.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if storedInvite.ResponseCount != 1 || storedInvite.Going != 0 ||
		storedInvite.Maybe != 1 || storedInvite.Declined != 0 ||
		storedInvite.Adults != 0 || storedInvite.Children != 0 {
		t.Fatalf("counters after replacement = %+v", storedInvite)
	}
	replayedYes, err := service.SubmitInviteResponse(userContext("guest-1"), yesCommand)
	if err != nil {
		t.Fatalf("replay original yes after maybe: %v", err)
	}
	if replayedYes.Response.Status != dbo4invitus.ResponseStatusYes ||
		replayedYes.Created ||
		replayedYes.Changed {
		t.Fatalf("replayed original yes = %+v", replayedYes)
	}
	storedInvite, err = service.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite after old replay: %v", err)
	}
	if storedInvite.ResponseCount != 1 || storedInvite.Going != 0 ||
		storedInvite.Maybe != 1 || storedInvite.Declined != 0 {
		t.Fatalf("old replay changed latest counters: %+v", storedInvite)
	}

	no, err := service.SubmitInviteResponse(userContext("guest-1"), SubmitInviteResponseCommand{
		OperationID: "respond-no",
		RequestID:   "request-no",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusNo,
	})
	if err != nil {
		t.Fatalf("replace with no: %v", err)
	}
	if no.ResponseID != yes.ResponseID {
		t.Fatalf("response ID changed: yes=%q no=%q", yes.ResponseID, no.ResponseID)
	}
	storedInvite, err = service.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if storedInvite.ResponseCount != 1 || storedInvite.Going != 0 ||
		storedInvite.Maybe != 0 || storedInvite.Declined != 1 {
		t.Fatalf("counters after no = %+v", storedInvite)
	}
}

func TestServiceSubmitInviteResponse_OpenInviteLimit(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	command := happeningInviteCommand(dbo4invitus.InviteKindOpen)
	command.Limit = 1
	invite := createHappeningInvite(t, service, command)

	for index, userID := range []string{"guest-1", "guest-2"} {
		_, err := service.SubmitInviteResponse(userContext(userID), SubmitInviteResponseCommand{
			OperationID: fmt.Sprintf("respond-%d", index),
			RequestID:   fmt.Sprintf("request-%d", index),
			InviteID:    invite.InviteID,
			Status:      dbo4invitus.ResponseStatusYes,
			Adults:      1,
		})
		if index == 0 && err != nil {
			t.Fatalf("first response: %v", err)
		}
		if index == 1 && !errors.Is(err, ErrInviteLimitReached) {
			t.Fatalf("second response error = %v, want ErrInviteLimitReached", err)
		}
	}
	storedInvite, err := service.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if storedInvite.ResponseCount != 1 || storedInvite.Going != 1 {
		t.Fatalf("limited invite counters = %+v", storedInvite)
	}
}

type failWriteDB struct {
	dal.DB
	failInsertAt int
	failSetAt    int
}

type failWriteTx struct {
	dal.ReadwriteTransaction
	failInsertAt int
	failSetAt    int
	insertCalls  int
	setCalls     int
}

func (db failWriteDB) RunReadwriteTransaction(
	ctx context.Context,
	worker dal.RWTxWorker,
	options ...dal.TransactionOption,
) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, &failWriteTx{
			ReadwriteTransaction: tx,
			failInsertAt:         db.failInsertAt,
			failSetAt:            db.failSetAt,
		})
	}, options...)
}

func (tx *failWriteTx) Insert(
	ctx context.Context,
	rec record.Record,
	options ...dal.InsertOption,
) error {
	tx.insertCalls++
	if tx.insertCalls == tx.failInsertAt {
		return errors.New("injected insert failure")
	}
	return tx.ReadwriteTransaction.Insert(ctx, rec, options...)
}

func (tx *failWriteTx) Set(ctx context.Context, rec record.Record) error {
	tx.setCalls++
	if tx.setCalls == tx.failSetAt {
		return errors.New("injected set failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, rec)
}

func TestServiceCreateInvite_DoesNotContinueAfterInviteWriteFailure(t *testing.T) {
	t.Parallel()

	memoryDB := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(failWriteDB{DB: memoryDB, failInsertAt: 1}, "host-1")
	_, err := service.CreateInvite(userContext("host-1"), happeningInviteCommand(dbo4invitus.InviteKindOpen))
	if err == nil || !strings.Contains(err.Error(), "injected insert failure") {
		t.Fatalf("CreateInvite error = %v, want injected failure", err)
	}
	reader := newUnifiedInviteTestService(memoryDB, "host-1")
	if _, err = reader.getInvite(context.Background(), "invite-1"); !errors.Is(err, ErrInviteNotFound) {
		t.Fatalf("invite survived rolled-back transaction: %v", err)
	}
}

func TestServiceSubmitInviteResponse_DoesNotPersistAfterCounterWriteFailure(t *testing.T) {
	t.Parallel()

	memoryDB := sneatcoretesting.NewMemoryDB()
	writer := newUnifiedInviteTestService(memoryDB, "host-1")
	invite := createHappeningInvite(t, writer, happeningInviteCommand(dbo4invitus.InviteKindOpen))
	failingService := newUnifiedInviteTestService(failWriteDB{DB: memoryDB, failSetAt: 1}, "host-1")

	_, err := failingService.SubmitInviteResponse(userContext("guest-1"), SubmitInviteResponseCommand{
		OperationID: "respond-failing",
		RequestID:   "request-failing",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusYes,
		Adults:      1,
	})
	if err == nil || !strings.Contains(err.Error(), "injected set failure") {
		t.Fatalf("SubmitInviteResponse error = %v, want injected failure", err)
	}
	storedInvite, err := writer.getInvite(context.Background(), invite.InviteID)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if storedInvite.ResponseCount != 0 || storedInvite.Going != 0 {
		t.Fatalf("invite counters survived rollback: %+v", storedInvite)
	}
	responseID := inviteResponseID(invite.InviteID, "guest-1")
	if _, err = writer.getInviteResponse(context.Background(), responseID); !errors.Is(err, ErrInviteResponseNotFound) {
		t.Fatalf("response persisted after counter write failure: %v", err)
	}
}
