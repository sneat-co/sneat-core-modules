package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestServiceGetMyInviteResponse_IsActorAwareAndReturnsResponseID(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	invite := createHappeningInvite(t, service, happeningInviteCommand(dbo4invitus.InviteKindTargeted))
	submitted, err := service.SubmitInviteResponse(userContext("invitee-1"), SubmitInviteResponseCommand{
		OperationID: "respond-targeted",
		RequestID:   "request-targeted",
		InviteID:    invite.InviteID,
		Status:      dbo4invitus.ResponseStatusMaybe,
	})
	if err != nil {
		t.Fatalf("SubmitInviteResponse: %v", err)
	}

	got, err := service.GetMyInviteResponse(userContext("invitee-1"), invite.InviteID)
	if err != nil {
		t.Fatalf("GetMyInviteResponse: %v", err)
	}
	if got.ResponseID == "" || got.ResponseID != submitted.ResponseID {
		t.Fatalf("response ID = %q, want %q", got.ResponseID, submitted.ResponseID)
	}
	if got.Response.ResponderUserID != "invitee-1" || got.Response.Status != dbo4invitus.ResponseStatusMaybe {
		t.Fatalf("response = %+v", got.Response)
	}
	if _, err = service.GetMyInviteResponse(userContext("other-user"), invite.InviteID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other user's lookup error = %v, want ErrForbidden", err)
	}
}

func TestServiceGetMyInviteResponse_EmptyResult(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	invite := createHappeningInvite(t, service, happeningInviteCommand(dbo4invitus.InviteKindOpen))

	_, err := service.GetMyInviteResponse(userContext("guest-without-response"), invite.InviteID)
	if !errors.Is(err, ErrInviteResponseNotFound) {
		t.Fatalf("GetMyInviteResponse error = %v, want ErrInviteResponseNotFound", err)
	}
}

func TestServiceResolveInvite_EnforcesRecipientAndDeadline(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	targeted := createHappeningInvite(t, service, happeningInviteCommand(dbo4invitus.InviteKindTargeted))

	if _, err := service.ResolveInvite(userContext("invitee-1"), targeted.InviteID); err != nil {
		t.Fatalf("intended recipient ResolveInvite: %v", err)
	}
	if _, err := service.ResolveInvite(userContext("other-user"), targeted.InviteID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other user ResolveInvite error = %v, want ErrForbidden", err)
	}

	expiredDB := sneatcoretesting.NewMemoryDB()
	expiredService := newUnifiedInviteTestService(expiredDB, "host-1")
	expiredCommand := happeningInviteCommand(dbo4invitus.InviteKindOpen)
	expiredCommand.RsvpBy = ptrTime(unifiedInviteTestNow)
	expired := createHappeningInvite(t, expiredService, expiredCommand)
	if _, err := expiredService.ResolveInvite(userContext("guest"), expired.InviteID); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("past-deadline ResolveInvite error = %v, want ErrInviteClosed", err)
	}
	if _, err := expiredService.SubmitInviteResponse(userContext("guest"), SubmitInviteResponseCommand{
		OperationID: "closed-response",
		RequestID:   "closed-response-request",
		InviteID:    expired.InviteID,
		Status:      dbo4invitus.ResponseStatusYes,
	}); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("past-deadline SubmitInviteResponse error = %v, want ErrInviteClosed", err)
	}
}

func ptrTime(value time.Time) *time.Time { return &value }

func TestServiceListInviteResponsesByTarget_FiltersAndReturnsIDs(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	inviteIDs := []string{"invite-event-1", "invite-event-2"}
	nextInviteID := 0
	service := NewService(
		db,
		WithClock(func() time.Time { return unifiedInviteTestNow }),
		WithInviteIDGenerator(func() (string, error) {
			id := inviteIDs[nextInviteID]
			nextInviteID++
			return id, nil
		}),
		WithSpaceMembershipAuthorizer(membershipAuthorizer{
			members: map[string]map[string]bool{"space-1": {"host-1": true}},
		}),
		WithTargetLifecycleAuthorizer(&targetLifecycleAuthorizer{}),
	)
	target1 := dbo4invitus.NewHappeningTarget("space-1", "happening-1")
	target2 := dbo4invitus.NewHappeningTarget("space-1", "happening-2")
	create := func(operationID string, target dbo4invitus.Target) CreateInviteResult {
		t.Helper()
		result, err := service.CreateInvite(userContext("host-1"), CreateInviteCommand{
			OperationID: operationID,
			RequestID:   "request-" + operationID,
			Kind:        dbo4invitus.InviteKindOpen,
			Channel:     "telegram",
			Target:      target,
		})
		if err != nil {
			t.Fatalf("CreateInvite(%s): %v", operationID, err)
		}
		return result
	}
	event1Invite := create("create-event-1", target1)
	event2Invite := create("create-event-2", target2)

	submit := func(userID, operationID, inviteID string) string {
		t.Helper()
		result, err := service.SubmitInviteResponse(userContext(userID), SubmitInviteResponseCommand{
			OperationID: operationID,
			RequestID:   "request-" + operationID,
			InviteID:    inviteID,
			Status:      dbo4invitus.ResponseStatusYes,
			Adults:      1,
		})
		if err != nil {
			t.Fatalf("SubmitInviteResponse(%s): %v", operationID, err)
		}
		return result.ResponseID
	}
	event1ResponseIDs := map[string]bool{
		submit("guest-1", "respond-event-1-a", event1Invite.InviteID): true,
		submit("guest-2", "respond-event-1-b", event1Invite.InviteID): true,
	}
	event2ResponseID := submit("guest-1", "respond-event-2", event2Invite.InviteID)

	event1Responses, err := service.ListInviteResponsesByTarget(userContext("host-1"), target1)
	if err != nil {
		t.Fatalf("ListInviteResponsesByTarget(event1): %v", err)
	}
	if event1Responses.Truncated || len(event1Responses.Responses) != 2 {
		t.Fatalf("event1 result = %+v", event1Responses)
	}
	for _, response := range event1Responses.Responses {
		if !event1ResponseIDs[response.ResponseID] {
			t.Fatalf("unexpected event1 response ID %q", response.ResponseID)
		}
		if response.Response.Target.IndexKey() != target1.IndexKey() {
			t.Fatalf("response target = %+v, want %+v", response.Response.Target, target1)
		}
	}

	event2Responses, err := service.ListInviteResponsesByTarget(userContext("host-1"), target2)
	if err != nil {
		t.Fatalf("ListInviteResponsesByTarget(event2): %v", err)
	}
	if len(event2Responses.Responses) != 1 || event2Responses.Responses[0].ResponseID != event2ResponseID {
		t.Fatalf("event2 result = %+v, want response %q", event2Responses, event2ResponseID)
	}

	empty, err := service.ListInviteResponsesByTarget(
		userContext("host-1"),
		dbo4invitus.NewHappeningTarget("space-1", "happening-without-responses"),
	)
	if err != nil {
		t.Fatalf("ListInviteResponsesByTarget(empty): %v", err)
	}
	if empty.Truncated || len(empty.Responses) != 0 {
		t.Fatalf("empty result = %+v", empty)
	}
}

func TestServiceListInviteResponsesByTarget_AuthorizationAndValidation(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(db, "host-1")
	target := dbo4invitus.NewHappeningTarget("space-1", "happening-1")

	if _, err := service.ListInviteResponsesByTarget(userContext("not-a-member"), target); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-member error = %v, want ErrForbidden", err)
	}
	if _, err := service.ListInviteResponsesByTarget(
		userContext("host-1"),
		dbo4invitus.Target{Type: dbo4invitus.TargetTypeHappening, IDs: []string{"space-1"}},
	); err == nil {
		t.Fatal("invalid target unexpectedly succeeded")
	}
	if _, err := service.ListInviteResponsesByTarget(
		userContext("host-1"),
		dbo4invitus.Target{Type: dbo4invitus.TargetTypeUser, IDs: []string{"user-1"}},
	); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-space target error = %v, want ErrForbidden", err)
	}
}

type queryErrorDB struct {
	dal.DB
	err error
}

type queryErrorReadTx struct {
	dal.ReadTransaction
	err error
}

func (db queryErrorDB) RunReadonlyTransaction(
	ctx context.Context,
	worker dal.ROTxWorker,
	options ...dal.TransactionOption,
) error {
	return db.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return worker(ctx, queryErrorReadTx{ReadTransaction: tx, err: db.err})
	}, options...)
}

func (tx queryErrorReadTx) ExecuteQueryToRecordsReader(
	context.Context,
	dal.Query,
) (dal.RecordsReader, error) {
	return nil, tx.err
}

func TestServiceListInviteResponsesByTarget_QueryError(t *testing.T) {
	t.Parallel()

	expected := errors.New("query unavailable")
	memoryDB := sneatcoretesting.NewMemoryDB()
	service := newUnifiedInviteTestService(queryErrorDB{DB: memoryDB, err: expected}, "host-1")
	_, err := service.ListInviteResponsesByTarget(
		userContext("host-1"),
		dbo4invitus.NewHappeningTarget("space-1", "happening-1"),
	)
	if !errors.Is(err, expected) {
		t.Fatalf("ListInviteResponsesByTarget error = %v, want %v", err, expected)
	}
	if got := fmt.Sprint(err); got == expected.Error() {
		t.Fatalf("query error lacks operation context: %q", got)
	}
}
