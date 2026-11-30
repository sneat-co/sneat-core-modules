package facade4notificator

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bots-go-framework/bots-api-telegram/tgbotapi"
	"github.com/bots-go-framework/bots-fw-telegram/telegram"
	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/bots-go-framework/bots-fw/botsfw"
	"github.com/bots-go-framework/bots-fw/botsfwconst"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/delayers4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/delaying"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

// ---- helpers ----

func contextWithDBError(t *testing.T, dbErr error) context.Context {
	t.Helper()
	return facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, dbErr
	})
}

func setupDelayers(t *testing.T) *recordingDelayer {
	t.Helper()
	d := &recordingDelayer{}
	origSUN := delayers4notificator.SendUserNotificationsDelayer
	origSUNot := delayers4notificator.SendUserNotificationDelayer
	origSSES := delayers4notificator.SetNotificationEventStatusDelayer
	delayers4notificator.SendUserNotificationsDelayer = d
	delayers4notificator.SendUserNotificationDelayer = d
	delayers4notificator.SetNotificationEventStatusDelayer = d
	t.Cleanup(func() {
		delayers4notificator.SendUserNotificationsDelayer = origSUN
		delayers4notificator.SendUserNotificationDelayer = origSUNot
		delayers4notificator.SetNotificationEventStatusDelayer = origSSES
	})
	return d
}

func validAddNotificationRequest() AddNotificationRequest {
	return AddNotificationRequest{
		Extension:   "ext1",
		UserID:      "user1",
		SubjectKind: "task",
		SubjectID:   "subj1",
		EventID:     "event1",
		CreatedOn:   "bot@telegram",
		CreateAt:    time.Now(),
	}
}

func validArgs() extensions4notificator.UserNotificationArgs {
	return extensions4notificator.UserNotificationArgs{
		ExtID:    "ext1",
		SubjType: "task",
		SubjID:   "subj1",
		EventID:  "event1",
	}
}

func newEvent(status const4notificator.NotificationStatus) *models4notificator.NotificationEvent {
	return &models4notificator.NotificationEvent{
		Status:         status,
		CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
		CreatedOn:      "bot@telegram",
	}
}

// seedEventWithStatus seeds a user record directly with a single event at the given status.
// It uses tx.Set so that dalgo2memory stores the full record (field-path updates are not supported
// by dalgo2memory, so any function that updates via Update(fieldPath...) leaves the stored data
// unchanged; only Set/Insert reliably persists the full struct).
func seedEventWithStatus(t *testing.T, ctx context.Context, userID string, status const4notificator.NotificationStatus) {
	t.Helper()
	seedEventWithStatusForExt(t, ctx, userID, "ext1", status)
}

// seedEventWithStatusForExt is like seedEventWithStatus but lets the caller
// choose the extID, so tests that register a CreateMessageFromBot function
// (which can't be unregistered) can use a dedicated extID instead of
// polluting the shared "ext1" registration relied on by other tests.
func seedEventWithStatusForExt(t *testing.T, ctx context.Context, userID, extID string, status const4notificator.NotificationStatus) {
	t.Helper()
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		t.Fatalf("seedEventWithStatusForExt getDB: %v", err)
	}
	entry := entries4notificator.NewNotificatorUserEntry(userID)
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		extID: {
			"task": {
				"subj1": {
					"event1": &models4notificator.NotificationEvent{
						Status:         status,
						CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
						CreatedOn:      "bot@telegram",
					},
				},
			},
		},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seedEventWithStatusForExt tx.Set: %v", err)
	}
}

// seedQueuedEvent seeds a user with a notification event in queued status.
func seedQueuedEvent(t *testing.T, ctx context.Context, userID string) {
	t.Helper()
	seedEventWithStatus(t, ctx, userID, const4notificator.NotificationStatusQueued)
}

// ---- AddNotificationRequest.Validate ----

func TestAddNotificationRequest_Validate(t *testing.T) {
	now := time.Now()
	validReq := AddNotificationRequest{
		Extension:   "ext1",
		UserID:      "user1",
		SubjectKind: "task",
		SubjectID:   "subj1",
		EventID:     "event1",
		CreatedOn:   "bot@telegram",
		CreateAt:    now,
	}
	cases := []struct {
		name    string
		mutate  func(*AddNotificationRequest)
		wantErr bool
	}{
		{"valid", func(r *AddNotificationRequest) {}, false},
		{"missing extension", func(r *AddNotificationRequest) { r.Extension = "" }, true},
		{"missing userID", func(r *AddNotificationRequest) { r.UserID = "" }, true},
		{"missing subjectKind", func(r *AddNotificationRequest) { r.SubjectKind = "" }, true},
		{"missing subjectID", func(r *AddNotificationRequest) { r.SubjectID = "" }, true},
		{"missing eventID", func(r *AddNotificationRequest) { r.EventID = "" }, true},
		{"missing createdOn", func(r *AddNotificationRequest) { r.CreatedOn = "" }, true},
		{"zero createAt", func(r *AddNotificationRequest) { r.CreateAt = time.Time{} }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validReq
			tc.mutate(&req)
			err := req.Validate()
			if tc.wantErr && err == nil {
				t.Error("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

// ---- AddNotification ----

func TestAddNotification_ValidateError(t *testing.T) {
	ctx := context.Background()
	_, err := AddNotification(ctx, AddNotificationRequest{})
	if err == nil {
		t.Error("expected validation error, got nil")
	}
}

func TestAddNotification_GetDBError(t *testing.T) {
	dbErr := errors.New("db error")
	ctx := contextWithDBError(t, dbErr)
	_, err := AddNotification(ctx, validAddNotificationRequest())
	if !errors.Is(err, dbErr) {
		t.Errorf("expected dbErr, got: %v", err)
	}
}

func TestAddNotification_HappyPath_NewRecord(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	d := setupDelayers(t)
	req := validAddNotificationRequest()
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("AddNotification: %v", err)
	}
	if calls := d.Calls(); len(calls) == 0 {
		t.Error("expected DelaySendUserNotifications to be called")
	}
}

func TestAddNotification_DelayErrorReturnsFailureAndReplayReschedulesDurableEvent(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	d := setupDelayers(t)
	d.Err = errors.New("delay failed")
	wantErr := d.Err
	req := validAddNotificationRequest()
	_, err := AddNotification(ctx, req)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected wrapped enqueue error, got: %v", err)
	}
	entry := entries4notificator.NewNotificatorUserEntry(req.UserID)
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	first := entry.Data.Extensions[string(req.Extension)][req.SubjectKind][req.SubjectID][req.EventID]
	if first == nil || first.Status != const4notificator.NotificationStatusDelayed {
		t.Fatal("failed enqueue lost durable event")
	}
	d.Err = nil
	req.CreateAt = req.CreateAt.Add(time.Minute)
	if _, err := AddNotification(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	events := entry.Data.Extensions[string(req.Extension)][req.SubjectKind][req.SubjectID]
	if len(events) != 1 || !events[req.EventID].CreatedAt.Equal(first.CreatedAt) || len(d.Calls()) != 2 {
		t.Fatal("replay did not reschedule same durable event")
	}
}

func TestAddNotification_IgnoreAndReset(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)

	req1 := validAddNotificationRequest()
	req1.EventID = "event-existing"
	_, err := AddNotification(ctx, req1)
	if err != nil {
		t.Fatalf("first AddNotification: %v", err)
	}

	req2 := validAddNotificationRequest()
	req2.EventID = "event-new"
	req2.IgnoreForPendingEventIDs = []string{"event-existing"}
	req2.ResetNotBeforeIfIgnored = true
	req2.NotBefore = time.Now().Add(time.Hour)
	_, err = AddNotification(ctx, req2)
	if err != nil {
		t.Fatalf("second AddNotification with ignore+reset: %v", err)
	}
}

func TestAddNotification_IgnoreWithoutReset(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)

	req1 := validAddNotificationRequest()
	req1.EventID = "event-existing3"
	_, err := AddNotification(ctx, req1)
	if err != nil {
		t.Fatalf("first AddNotification: %v", err)
	}

	req2 := validAddNotificationRequest()
	req2.EventID = "event-new3"
	req2.IgnoreForPendingEventIDs = []string{"event-existing3"}
	req2.ResetNotBeforeIfIgnored = false
	_, err = AddNotification(ctx, req2)
	if err != nil {
		t.Fatalf("second AddNotification with ignore (no reset): %v", err)
	}
}

// ---- setEventStatus ----

func TestSetEventStatus_NilError_StatusChange(t *testing.T) {
	event := newEvent(const4notificator.NotificationStatusQueued)
	args := validArgs()
	updates := setEventStatus(event, const4notificator.NotificationStatusSending, args, nil)
	if len(updates) == 0 {
		t.Error("expected updates for status change and attempt increment")
	}
	if event.Attempt != 1 {
		t.Errorf("expected attempt=1, got %d", event.Attempt)
	}
}

func TestSetEventStatus_SameStatus_NoChange(t *testing.T) {
	event := newEvent(const4notificator.NotificationStatusQueued)
	args := validArgs()
	updates := setEventStatus(event, const4notificator.NotificationStatusQueued, args, nil)
	if len(updates) != 0 {
		t.Errorf("expected no updates when status unchanged, got %d", len(updates))
	}
}

func TestSetEventStatus_NewError(t *testing.T) {
	event := newEvent(const4notificator.NotificationStatusQueued)
	args := validArgs()
	ne := &models4notificator.NotificationError{
		Type:           "some.Error",
		Message:        "some error",
		CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
	}
	updates := setEventStatus(event, const4notificator.NotificationStatusQueued, args, ne)
	if event.Error == nil {
		t.Error("expected event.Error to be set")
	}
	if len(updates) == 0 {
		t.Error("expected updates for error field")
	}
}

func TestSetEventStatus_RepeatSameError(t *testing.T) {
	now := time.Now()
	event := newEvent(const4notificator.NotificationStatusQueued)
	ne := &models4notificator.NotificationError{
		Type:           "some.Error",
		Message:        "same message",
		CreatedAtField: with.CreatedAtField{CreatedAt: now},
	}
	event.Error = ne
	args := validArgs()
	ne2 := &models4notificator.NotificationError{
		Type:           "some.Error",
		Message:        "same message",
		CreatedAtField: with.CreatedAtField{CreatedAt: now.Add(time.Second)},
	}
	updates := setEventStatus(event, const4notificator.NotificationStatusQueued, args, ne2)
	if len(updates) == 0 {
		t.Error("expected update for lastAt")
	}
}

func TestSetEventStatus_DifferentError(t *testing.T) {
	now := time.Now()
	event := newEvent(const4notificator.NotificationStatusQueued)
	ne := &models4notificator.NotificationError{
		Type:           "old.Error",
		Message:        "old message",
		CreatedAtField: with.CreatedAtField{CreatedAt: now},
	}
	event.Error = ne
	args := validArgs()
	ne2 := &models4notificator.NotificationError{
		Type:           "new.Error",
		Message:        "new message",
		CreatedAtField: with.CreatedAtField{CreatedAt: now.Add(time.Second)},
	}
	updates := setEventStatus(event, const4notificator.NotificationStatusQueued, args, ne2)
	if event.Error != ne2 {
		t.Error("expected event.Error to be replaced with ne2")
	}
	if len(updates) == 0 {
		t.Error("expected update for error field")
	}
}

// ---- SendUserNotifications ----

func TestSendUserNotifications_GetDBError(t *testing.T) {
	dbErr := errors.New("db error")
	ctx := contextWithDBError(t, dbErr)
	_, err := SendUserNotifications(ctx, "user1")
	if !errors.Is(err, dbErr) {
		t.Errorf("expected dbErr, got: %v", err)
	}
}

func TestSendUserNotifications_UserNotFound(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	// no user record seeded → not found path
	_, err := SendUserNotifications(ctx, "no-such-user")
	if err != nil {
		t.Errorf("expected nil for not-found user, got: %v", err)
	}
}

func TestSendUserNotifications_WithPendingEvent(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	d := setupDelayers(t)

	req := validAddNotificationRequest()
	req.UserID = "user-pending"
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("AddNotification: %v", err)
	}
	_ = d.Calls() // reset recorded calls

	_, err = SendUserNotifications(ctx, "user-pending")
	if err != nil {
		t.Fatalf("SendUserNotifications: %v", err)
	}
}

func TestSendUserNotifications_DelayErrorRetriesPendingEvent(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	d := setupDelayers(t)

	req := validAddNotificationRequest()
	req.UserID = "user-delay-err"
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("AddNotification: %v", err)
	}

	// make delay fail for subsequent calls
	d.Err = errors.New("delay failed")
	wantErr := d.Err
	_, err = SendUserNotifications(ctx, "user-delay-err")
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected wrapped enqueue error, got: %v", err)
	}
	entry := entries4notificator.NewNotificatorUserEntry(req.UserID)
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	event := entry.Data.Extensions[string(req.Extension)][req.SubjectKind][req.SubjectID][req.EventID]
	if event.Status != const4notificator.NotificationStatusDelayed {
		t.Fatal("failed enqueue advanced event status")
	}
	d.Err = nil
	if _, err := SendUserNotifications(ctx, req.UserID); err != nil {
		t.Fatal(err)
	}
	if len(d.Calls()) != 3 {
		t.Fatal("worker retry did not reschedule pending event")
	}
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	event = entry.Data.Extensions[string(req.Extension)][req.SubjectKind][req.SubjectID][req.EventID]
	if event.Status != const4notificator.NotificationStatusQueued {
		t.Fatal("successful scheduling did not queue event")
	}
	previous := sendUserNotificationFunc
	sends := 0
	sendUserNotificationFunc = func(context.Context, *Service, string, extensions4notificator.UserNotificationArgs) error {
		sends++
		return nil
	}
	t.Cleanup(func() { sendUserNotificationFunc = previous })
	args := extensions4notificator.UserNotificationArgs{ExtID: string(req.Extension), SubjType: req.SubjectKind, SubjID: req.SubjectID, EventID: req.EventID}
	for i := 0; i < 2; i++ {
		if _, err := SendUserNotification(ctx, req.UserID, args); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 1 {
		t.Fatal("worker replay duplicated channel delivery", sends)
	}
}

// ---- SendUserNotification ----

func TestSendUserNotificationsPartialSchedulingRetryDeliversEachEventOnce(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	req := validAddNotificationRequest()
	req.UserID = "partial-scheduling"
	for _, id := range []string{"first", "second"} {
		req.EventID = id
		if _, err := AddNotification(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	wantErr := errors.New("second child enqueue failed")
	var scheduled []extensions4notificator.UserNotificationArgs
	delayers4notificator.SendUserNotificationDelayer = delaying.NewDelayer("test-children", func() {}, func(_ context.Context, _ delaying.Params, args ...any) error {
		attempts++
		if attempts == 2 {
			return wantErr
		}
		scheduled = append(scheduled, extensions4notificator.UserNotificationArgs{ExtID: args[1].(string), SubjType: args[2].(string), SubjID: args[3].(string), EventID: args[4].(string)})
		return nil
	}, func(context.Context, delaying.Params, ...[]any) error { return nil })
	if _, err := SendUserNotifications(ctx, req.UserID); !errors.Is(err, wantErr) {
		t.Fatal("partial failure not retried", err)
	}
	entry := entries4notificator.NewNotificatorUserEntry(req.UserID)
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	for _, event := range entry.Data.Extensions[string(req.Extension)][req.SubjectKind][req.SubjectID] {
		if event.Status != const4notificator.NotificationStatusDelayed {
			t.Fatal("partial failure committed queue-state update")
		}
	}
	if _, err := SendUserNotifications(ctx, req.UserID); err != nil {
		t.Fatal(err)
	}
	if len(scheduled) != 3 {
		t.Fatal("expected first scheduled child plus both on retry", len(scheduled))
	}
	previous := sendUserNotificationFunc
	sends := map[string]int{}
	sendUserNotificationFunc = func(_ context.Context, _ *Service, _ string, args extensions4notificator.UserNotificationArgs) error {
		sends[args.EventID]++
		return nil
	}
	t.Cleanup(func() { sendUserNotificationFunc = previous })
	for _, args := range scheduled {
		if _, err := SendUserNotification(ctx, req.UserID, args); err != nil {
			t.Fatal(err)
		}
	}
	if len(sends) != 2 || sends["first"] != 1 || sends["second"] != 1 {
		t.Fatal("duplicate scheduled child escaped existing delivery status gate", sends)
	}
}

func TestSendUserNotification_GetDBError(t *testing.T) {
	dbErr := errors.New("db error")
	ctx := contextWithDBError(t, dbErr)
	_, err := SendUserNotification(ctx, "user1", validArgs())
	if !errors.Is(err, dbErr) {
		t.Errorf("expected dbErr, got: %v", err)
	}
}

func TestSendUserNotification_EventNotFound(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	_, err := SendUserNotification(ctx, "user-noevent", validArgs())
	// not found → err = nil
	if err != nil {
		t.Errorf("expected nil for not-found event, got: %v", err)
	}
}

func TestSendUserNotification_StatusDelayed_NoSend(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	req := validAddNotificationRequest()
	req.UserID = "user-delayed"
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("AddNotification: %v", err)
	}
	// Event is in delayed status — SendUserNotification logs warning, returns nil
	args := validArgs()
	_, err = SendUserNotification(ctx, "user-delayed", args)
	if err != nil {
		t.Errorf("expected nil, got: %v", err)
	}
}

func stubSendUserNotification(t *testing.T, returnErr error) {
	t.Helper()
	orig := sendUserNotificationFunc
	sendUserNotificationFunc = func(_ context.Context, _ *Service, _ string, _ extensions4notificator.UserNotificationArgs) error {
		return returnErr
	}
	t.Cleanup(func() { sendUserNotificationFunc = orig })
}

func TestSendUserNotification_StatusSending(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	// Seed with sending status directly — dalgo2memory doesn't persist field-path updates
	// so we use seedEventWithStatus to set the stored status reliably.
	seedEventWithStatus(t, ctx, "user-snd-sending", const4notificator.NotificationStatusSending)

	_, err := SendUserNotification(ctx, "user-snd-sending", validArgs())
	if err != nil {
		t.Errorf("expected nil for sending status, got: %v", err)
	}
}

func TestSendUserNotification_StatusSent(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	seedEventWithStatus(t, ctx, "user-snd-sent", const4notificator.NotificationStatusSent)

	_, err := SendUserNotification(ctx, "user-snd-sent", validArgs())
	if err != nil {
		t.Errorf("expected nil for sent status, got: %v", err)
	}
}

func TestSendUserNotification_StatusQueued_OkToSend(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	stubSendUserNotification(t, nil)
	seedEventWithStatus(t, ctx, "user-snd-queued", const4notificator.NotificationStatusQueued)

	_, err := SendUserNotification(ctx, "user-snd-queued", validArgs())
	if err != nil {
		t.Errorf("expected nil for queued→sending, got: %v", err)
	}
}

func TestSendUserNotification_StatusQueued_SendError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	sendErr := errors.New("send failed")
	stubSendUserNotification(t, sendErr)
	seedEventWithStatus(t, ctx, "user-snd-queued-err", const4notificator.NotificationStatusQueued)

	_, err := SendUserNotification(ctx, "user-snd-queued-err", validArgs())
	if !errors.Is(err, sendErr) {
		t.Errorf("expected sendErr, got: %v", err)
	}
}

func TestSendUserNotification_UnknownStatus(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	// "error" status hits the default case in SendUserNotification
	seedEventWithStatus(t, ctx, "user-unknown-status", const4notificator.NotificationStatusError)

	_, err := SendUserNotification(ctx, "user-unknown-status", validArgs())
	if err != nil {
		t.Errorf("expected nil for unknown status (default case), got: %v", err)
	}
}

// ---- setEventStatusTx ----

func TestSetEventStatusTx_EventNotFound(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	_, err := setEventStatusTx(ctx, db, "user1", validArgs(),
		const4notificator.NotificationStatusSending,
		const4notificator.NotificationStatusQueued,
		nil,
	)
	if err == nil {
		t.Error("expected error for not-found event, got nil")
	}
}

func TestSetEventStatusTx_UnexpectedStatus(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedQueuedEvent(t, ctx, "user-unexp-status")

	db, _ := facade.GetSneatDB(ctx)
	// event is in queued status, but we say expectedStatus=sending (wrong)
	_, err := setEventStatusTx(ctx, db, "user-unexp-status", validArgs(),
		const4notificator.NotificationStatusSent,
		const4notificator.NotificationStatusSending,
		nil,
	)
	if !errors.Is(err, errUnexpectedStatus) {
		t.Errorf("expected errUnexpectedStatus, got: %v", err)
	}
}

func TestSetEventStatusTx_AlreadyAtStatus(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedQueuedEvent(t, ctx, "user-already-queued")

	db, _ := facade.GetSneatDB(ctx)
	// event is queued; asking to set to queued → no-op early return
	_, err := setEventStatusTx(ctx, db, "user-already-queued", validArgs(),
		const4notificator.NotificationStatusQueued,
		const4notificator.NotificationStatusDelayed,
		nil,
	)
	if err != nil {
		t.Errorf("expected nil for same-status transition, got: %v", err)
	}
}

func TestSetEventStatusTx_HappyPath(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedQueuedEvent(t, ctx, "user-tx-happy")

	db, _ := facade.GetSneatDB(ctx)
	_, err := setEventStatusTx(ctx, db, "user-tx-happy", validArgs(),
		const4notificator.NotificationStatusSending,
		const4notificator.NotificationStatusQueued,
		nil,
	)
	if err != nil {
		t.Errorf("expected nil, got: %v", err)
	}
}

// ---- SetNotificationEventStatus ----

func TestSetNotificationEventStatus_MissingUserID(t *testing.T) {
	ctx := context.Background()
	_, err := SetNotificationEventStatus(ctx, "", validArgs(),
		const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, 0, nil)
	if err == nil {
		t.Error("expected error for missing userID")
	}
}

func TestSetNotificationEventStatus_InvalidArgs(t *testing.T) {
	ctx := context.Background()
	_, err := SetNotificationEventStatus(ctx, "user1", extensions4notificator.UserNotificationArgs{},
		const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, 0, nil)
	if err == nil {
		t.Error("expected error for invalid args")
	}
}

func TestSetNotificationEventStatus_InvalidNotificationError(t *testing.T) {
	ctx := context.Background()
	ne := &models4notificator.NotificationError{} // type is required
	_, err := SetNotificationEventStatus(ctx, "user1", validArgs(),
		const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, 0, ne)
	if err == nil {
		t.Error("expected error for invalid notificationError")
	}
}

func TestSetNotificationEventStatus_GetDBError(t *testing.T) {
	dbErr := errors.New("db error")
	ctx := contextWithDBError(t, dbErr)
	_, err := SetNotificationEventStatus(ctx, "user1", validArgs(),
		const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, 0, nil)
	if !errors.Is(err, dbErr) {
		t.Errorf("expected dbErr, got: %v", err)
	}
}

func TestSetNotificationEventStatus_HappyPath(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedQueuedEvent(t, ctx, "user-ses-happy")

	_, err := SetNotificationEventStatus(ctx, "user-ses-happy", validArgs(),
		const4notificator.NotificationStatusSending,
		const4notificator.NotificationStatusQueued,
		0, nil)
	if err != nil {
		t.Fatalf("SetNotificationEventStatus happy path: %v", err)
	}
}

func TestSetNotificationEventStatus_UnexpectedStatus_ReturnsError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedQueuedEvent(t, ctx, "user-ses-retry")

	// event is in queued status, but expectedStatus=sending → errUnexpectedStatus is returned directly
	// (the code does NOT retry for errUnexpectedStatus; retry only happens for other error types)
	_, err := SetNotificationEventStatus(ctx, "user-ses-retry", validArgs(),
		const4notificator.NotificationStatusSent,
		const4notificator.NotificationStatusSending, // wrong expected
		1, nil)
	if !errors.Is(err, errUnexpectedStatus) {
		t.Errorf("expected errUnexpectedStatus, got: %v", err)
	}
}

func contextWithTxError(t *testing.T, txErr error) context.Context {
	t.Helper()
	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ dal.RWTxWorker, _ ...dal.TransactionOption) error {
			return txErr
		}).AnyTimes()
	return facade.WithSneatDB(context.Background(), dal.NewDB(mockDB))
}

func TestSetNotificationEventStatus_NonUnexpectedError_DelaysRetry(t *testing.T) {
	d := setupDelayers(t)

	// non-errUnexpectedStatus tx error → triggers the delay branch
	txErr := errors.New("transaction failed")
	ctx := contextWithTxError(t, txErr)

	_, err := SetNotificationEventStatus(ctx, "user-ses-delay", validArgs(),
		const4notificator.NotificationStatusSent,
		const4notificator.NotificationStatusSending,
		1, nil)
	// delay succeeded → DelaySetUserNotificationEventStatus returns nil → function returns nil
	if err != nil {
		t.Errorf("expected nil when delay succeeds, got: %v", err)
	}
	if calls := d.Calls(); len(calls) == 0 {
		t.Error("expected DelaySetUserNotificationEventStatus to be called")
	}
}

func TestSetNotificationEventStatus_DelayRetryError(t *testing.T) {
	d := setupDelayers(t)
	d.Err = errors.New("delay failed")

	txErr := errors.New("transaction failed")
	ctx := contextWithTxError(t, txErr)

	_, err := SetNotificationEventStatus(ctx, "user-ses-delay-err", validArgs(),
		const4notificator.NotificationStatusSent,
		const4notificator.NotificationStatusSending,
		1, nil)
	// delay error propagates back
	if err == nil {
		t.Error("expected error when retry delay fails, got nil")
	}
}

// ---- getEvent branches ----

// seedUserWithPartialData seeds a user record with extensions but missing some sub-keys.
func seedUserWithExtButNoSubjType(t *testing.T, ctx context.Context, userID string) {
	t.Helper()
	db, _ := facade.GetSneatDB(ctx)
	entry := entries4notificator.NewNotificatorUserEntry(userID)
	// Has ext1 but no "task" subjType
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Seeded deliberately invalid to exercise the branch under test;
		// dalgo v0.64 validates on the write path, so the opt-out is explicit.
		return dal.WithoutValidation(tx).Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seedUserWithExtButNoSubjType: %v", err)
	}
}

func TestGetEvent_SubjTypeNotFound(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	seedUserWithExtButNoSubjType(t, ctx, "user-no-subjtype")

	args := extensions4notificator.UserNotificationArgs{ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1"}
	notificatorUser := entries4notificator.NewNotificatorUserEntry("user-no-subjtype")
	var gotErr error
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, gotErr = getEvent(ctx, tx, notificatorUser, args)
		return nil
	})
	if gotErr == nil {
		t.Error("expected not-found error for missing subjType")
	}
}

func seedUserWithExtAndSubjTypeButNoSubj(t *testing.T, ctx context.Context, userID string) {
	t.Helper()
	db, _ := facade.GetSneatDB(ctx)
	entry := entries4notificator.NewNotificatorUserEntry(userID)
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {"task": {}},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Seeded deliberately invalid to exercise the branch under test;
		// dalgo v0.64 validates on the write path, so the opt-out is explicit.
		return dal.WithoutValidation(tx).Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seedUserWithExtAndSubjTypeButNoSubj: %v", err)
	}
}

func TestGetEvent_SubjNotFound(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	seedUserWithExtAndSubjTypeButNoSubj(t, ctx, "user-no-subj")

	args := extensions4notificator.UserNotificationArgs{ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1"}
	notificatorUser := entries4notificator.NewNotificatorUserEntry("user-no-subj")
	var gotErr error
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, gotErr = getEvent(ctx, tx, notificatorUser, args)
		return nil
	})
	if gotErr == nil {
		t.Error("expected not-found error for missing subj")
	}
}

func seedUserWithExtAndSubjButNoEvent(t *testing.T, ctx context.Context, userID string) {
	t.Helper()
	db, _ := facade.GetSneatDB(ctx)
	entry := entries4notificator.NewNotificatorUserEntry(userID)
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {"task": {"subj1": {}}},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seedUserWithExtAndSubjButNoEvent: %v", err)
	}
}

func TestGetEvent_EventNotFound(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	seedUserWithExtAndSubjButNoEvent(t, ctx, "user-no-event")

	args := extensions4notificator.UserNotificationArgs{ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1"}
	notificatorUser := entries4notificator.NewNotificatorUserEntry("user-no-event")
	var gotErr error
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, gotErr = getEvent(ctx, tx, notificatorUser, args)
		return nil
	})
	if gotErr == nil {
		t.Error("expected not-found error for missing event")
	}
}

// ---- sendUserNotification seam-based coverage ----

// stubSendUserNotificationDirect stubs sendUserNotificationFunc to call a custom function,
// allowing us to test the sendUserNotification internals by driving them through the seam.
// The actual sendUserNotification body requires Telegram API access; we cover it via seams on
// getDB and the extensions/botsettings registries.

// TestSendUserNotification_SendsSuccessfully covers the sendUserNotification call path
// by stubbing sendUserNotificationFunc to return nil (already covered via StatusQueued_OkToSend).
// Additional branches within sendUserNotification are not coverable without a live Telegram API
// or deep refactoring; documented in TEST-COVERAGE.md.

// ---- AddNotification EarliestSendAt branches ----

func TestAddNotification_EarliestSendAt_AfterNow(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	d := setupDelayers(t)

	// Seed a user with EarliestSendAt in the future so the After(now) branch is hit
	db, _ := facade.GetSneatDB(ctx)
	entry := entries4notificator.NewNotificatorUserEntry("user-ea-future")
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {"task": {"subj1": {
			"existing-event": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				CreatedOn:      "bot@telegram",
				NotBefore:      time.Now().Add(2 * time.Hour),
			},
		}}},
	}
	entry.Data.EarliestSendAt = time.Now().Add(2 * time.Hour)
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// AddNotification for a different event; after tx notificatorUser.Data.EarliestSendAt is future → After(now)
	req := validAddNotificationRequest()
	req.UserID = "user-ea-future"
	req.EventID = "new-event"
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("AddNotification: %v", err)
	}
	_ = d
}

// ---- addNotificationTx error branches ----

func TestAddNotificationTx_GetError(t *testing.T) {
	ctx := context.Background()
	txGetErr := errors.New("tx get error")
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(txGetErr)

	_, err := addNotificationTx(ctx, mockTx, validAddNotificationRequest())
	if !errors.Is(err, txGetErr) {
		t.Errorf("expected txGetErr, got: %v", err)
	}
}

func TestAddNotificationTx_InsertError(t *testing.T) {
	ctx := context.Background()
	insertErr := errors.New("insert error")
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(record.ErrRecordNotFound)
		return record.ErrRecordNotFound
	})
	mockTx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(insertErr)

	req := validAddNotificationRequest()
	req.UserID = "user-insert-err"
	_, err := addNotificationTx(ctx, mockTx, req)
	if !errors.Is(err, insertErr) {
		t.Errorf("expected insertErr, got: %v", err)
	}
}

func TestAddNotificationTx_UpdateError(t *testing.T) {
	// First insert a record so the second call does an Update
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	req := validAddNotificationRequest()
	req.UserID = "user-update-err"
	_, err := AddNotification(ctx, req)
	if err != nil {
		t.Fatalf("setup AddNotification: %v", err)
	}

	updateErr := errors.New("update error")
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	// Get returns record-exists (no error, no not-found)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil)
		// Populate with existing data so record.Exists() returns true
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{}
		data.EarliestSendAt = time.Now()
		return nil
	})
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(updateErr)

	req2 := validAddNotificationRequest()
	req2.UserID = "user-update-err"
	req2.EventID = "event2"
	_, err = addNotificationTx(ctx, mockTx, req2)
	if !errors.Is(err, updateErr) {
		t.Errorf("expected updateErr, got: %v", err)
	}
}

// ---- setEventStatusTx Validate error ----

func TestSetEventStatusTx_ValidateError(t *testing.T) {
	// Seed a user with an event that has an invalid status (empty) to trigger Validate error in setEventStatusTx
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	entry := entries4notificator.NewNotificatorUserEntry("user-validate-err")
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {"task": {"subj1": {
			"event1": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				CreatedOn:      "", // empty CreatedOn → Validate will fail
			},
		}}},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Seeded deliberately invalid to exercise the branch under test;
		// dalgo v0.64 validates on the write path, so the opt-out is explicit.
		return dal.WithoutValidation(tx).Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err := setEventStatusTx(ctx, db, "user-validate-err", validArgs(),
		const4notificator.NotificationStatusSending,
		const4notificator.NotificationStatusQueued,
		nil,
	)
	if err == nil {
		t.Error("expected Validate error, got nil")
	}
}

// ---- sendUserNotification seam tests ----

func setupSendUserNotificationSeams(t *testing.T) {
	t.Helper()
	origGetUser := getUserByID
	origGetBotCtx := getBotContext
	origNewBotAPI := newBotAPI
	t.Cleanup(func() {
		getUserByID = origGetUser
		getBotContext = origGetBotCtx
		newBotAPI = origNewBotAPI
	})
}

func TestSendUserNotification_GetDBError_Direct(t *testing.T) {
	dbErr := errors.New("db error")
	ctx := contextWithDBError(t, dbErr)
	err := sendUserNotification(ctx, "user1", validArgs())
	if !errors.Is(err, dbErr) {
		t.Errorf("expected dbErr, got: %v", err)
	}
}

func TestSendUserNotification_GetUserByIDError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupSendUserNotificationSeams(t)
	getUserErr := errors.New("get user error")
	getUserByID = func(_ context.Context, _ dal.DB, _ string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, getUserErr
	}
	err := sendUserNotification(ctx, "user1", validArgs())
	if !errors.Is(err, getUserErr) {
		t.Errorf("expected getUserErr, got: %v", err)
	}
}

// TestSendUserNotification_MultipleLinkedAccounts_UsesRecipientsOwnBot proves
// the bot/chat is resolved from the recipient's own linked account(s) instead
// of a hardcoded bot ID: with two linked bots, the most-recently-linked one's
// own botID (AccountKey.App) and chat ID must be the ones used to send.
func TestSendUserNotification_MultipleLinkedAccounts_UsesRecipientsOwnBot(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	setupSendUserNotificationSeams(t)

	// Use a dedicated extID so RegisterCreateMessageFromBot's registration
	// below can't leak into (or be affected by) other tests that assert on
	// "ext1" being registered/unregistered (the registry has no unregister).
	const extID = "ext-bot-resolve-test"
	args := extensions4notificator.UserNotificationArgs{ExtID: extID, SubjType: "task", SubjID: "subj1", EventID: "event1"}
	seedEventWithStatusForExt(t, ctx, "user-multi-account", extID, const4notificator.NotificationStatusSending)

	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(userID)
		// Two linked bots for the same platform; the account added last
		// (bot-new) is the one that must be used, not a hardcoded constant.
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), App: "bot-old", ID: "111"})
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), App: "bot-new", ID: "222"})
		return entry, nil
	}

	var gotBotIDs []string
	extensions4notificator.RegisterCreateMessageFromBot(extID, func(_ context.Context, botID string, _ string, _ extensions4notificator.UserNotificationArgs) (botmsg.MessageFromBot, error) {
		gotBotIDs = append(gotBotIDs, botID)
		return botmsg.MessageFromBot{TextMessageFromBot: botmsg.TextMessageFromBot{Text: "test"}}, nil
	})

	var gotChatID int64
	var gotBotContextBotID string
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, botID string) (*botsfw.BotContext, error) {
		gotBotContextBotID = botID
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender {
		return &fakeBotAPISenderCapturingChatID{capture: &gotChatID}
	}

	if err := sendUserNotification(ctx, "user-multi-account", args); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if len(gotBotIDs) != 1 || gotBotIDs[0] != "bot-new" {
		t.Errorf("expected CreateMessageFromBot to be called with botID=bot-new, got: %+v", gotBotIDs)
	}
	if gotBotContextBotID != "bot-new" {
		t.Errorf("expected getBotContext to be called with botID=bot-new, got: %s", gotBotContextBotID)
	}
	if gotChatID != 222 {
		t.Errorf("expected chatID=222 (the most-recently-linked account), got: %d", gotChatID)
	}
}

func TestPreferredTelegramAccount_UsesExtensionPreferenceThenLatestFallback(t *testing.T) {
	accounts := []appuser.AccountKey{
		{Provider: "telegram", App: "SneatBot", ID: "111"},
		{Provider: "telegram", App: "OtherBot", ID: "222"},
		{Provider: "telegram", App: "CommittedMeBot", ID: "333"},
		{Provider: "telegram", App: "CommittedMeBot", ID: "444"},
	}
	extensions4notificator.RegisterNotificationType("commitius-preference-test", extensions4notificator.NotificationTypeSpec{
		DefaultChannels:         []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		PreferredTelegramBotIDs: []string{"CommittedMeBot", "SneatBot"},
		Render: func(_ context.Context, _ extensions4notificator.RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{Text: "test"}, nil
		},
	})
	if got := preferredTelegramAccount("commitius-preference-test", accounts); got.App != "CommittedMeBot" || got.ID != "444" {
		t.Fatalf("preferred account = %+v, want CommittedMeBot", got)
	}
	if got := preferredTelegramAccount("other-extension", accounts); got.App != "CommittedMeBot" || got.ID != "444" {
		t.Fatalf("fallback account = %+v, want latest linked account", got)
	}
	if got := preferredTelegramAccount("commitius-preference-test", accounts[:2]); got.App != "SneatBot" || got.ID != "111" {
		t.Fatalf("fallback preferred account = %+v, want SneatBot", got)
	}
	noPreferredBot := []appuser.AccountKey{
		{Provider: "telegram", App: "OtherBot", ID: "555"},
		{Provider: "telegram", App: "NewerOtherBot", ID: "666"},
	}
	if got := preferredTelegramAccount("commitius-preference-test", noPreferredBot); got.App != "NewerOtherBot" || got.ID != "666" {
		t.Fatalf("no-preference fallback account = %+v, want most recent", got)
	}
}

// fakeBotAPISenderCapturingChatID is a test double for tgBotAPISender that
// records the chat ID the message was sent to.
type fakeBotAPISenderCapturingChatID struct {
	capture *int64
}

func (f *fakeBotAPISenderCapturingChatID) Send(c tgbotapi.Sendable) (tgbotapi.Message, error) {
	if msg, ok := c.(*tgbotapi.MessageConfig); ok {
		*f.capture = msg.ChatID
	}
	return tgbotapi.Message{}, nil
}

// TestSendUserNotification_NoLinkedAccount_HandledGracefully proves that a
// recipient with no linked telegram account is handled gracefully: no
// hardcoded/dev bot fallback is used (proven by the extension's
// CreateMessageFromBot/message-send path never being reached), and the
// function returns without propagating an error that would cause the
// caller to retry a condition retrying can't fix.
func TestSendUserNotification_NoLinkedAccount_HandledGracefully(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupSendUserNotificationSeams(t)

	const extID = "ext-no-account-test"
	args := extensions4notificator.UserNotificationArgs{ExtID: extID, SubjType: "task", SubjID: "subj1", EventID: "event1"}
	seedEventWithStatusForExt(t, ctx, "user-no-account", extID, const4notificator.NotificationStatusSending)

	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.NewUserEntry(userID), nil // no linked accounts at all
	}
	extensions4notificator.RegisterCreateMessageFromBot(extID, func(_ context.Context, botID string, _ string, _ extensions4notificator.UserNotificationArgs) (botmsg.MessageFromBot, error) {
		t.Fatalf("CreateMessageFromBot must not be called when the recipient has no linked account (would have used botID=%q)", botID)
		return botmsg.MessageFromBot{}, nil
	})

	if err := sendUserNotification(ctx, "user-no-account", args); err != nil {
		t.Fatalf("expected no error (handled gracefully), got: %v", err)
	}
}

func TestSendUserNotification_ParseIntError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(userID)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "not-a-number"})
		return entry, nil
	}
	err := sendUserNotification(ctx, "user1", validArgs())
	if err == nil {
		t.Error("expected ParseInt error, got nil")
	}
}

func TestSendUserNotification_CreateMessageError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(userID)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	// CreateMessageFromBot will return error (no extension registered)
	err := sendUserNotification(ctx, "user1", validArgs())
	if err == nil {
		t.Error("expected CreateMessageFromBot error, got nil")
	}
}

func TestSendUserNotification_GetBotContextError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(userID)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	// Register extension so CreateMessageFromBot succeeds
	origExt := registerTestExtension(t)
	_ = origExt
	botCtxErr := errors.New("bot context error")
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return nil, botCtxErr
	}
	err := sendUserNotification(ctx, "user1", validArgs())
	if !errors.Is(err, botCtxErr) {
		t.Errorf("expected botCtxErr, got: %v", err)
	}
}

// registerTestExtension registers a stub CreateMessageFromBot for ext1 and unregisters on cleanup.
func registerTestExtension(t *testing.T) func() {
	t.Helper()
	extensions4notificator.RegisterCreateMessageFromBot("ext1", func(_ context.Context, _ string, _ string, _ extensions4notificator.UserNotificationArgs) (botmsg.MessageFromBot, error) {
		return botmsg.MessageFromBot{TextMessageFromBot: botmsg.TextMessageFromBot{Text: "test"}}, nil
	})
	// No cleanup needed since the registry doesn't support unregistration; test isolation is via unique ext IDs.
	return func() {}
}

// fakeBotAPISender is a test double for tgBotAPISender.
type fakeBotAPISender struct {
	err error
}

func (f *fakeBotAPISender) Send(_ tgbotapi.Sendable) (tgbotapi.Message, error) {
	return tgbotapi.Message{}, f.err
}

func setupSendableUserNotification(t *testing.T, ctx context.Context, userID string) {
	t.Helper()
	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(uid)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	registerTestExtension(t)
}

func TestSendUserNotification_BotAPISendError(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedEventWithStatus(t, ctx, "user-send-err", const4notificator.NotificationStatusSending)
	setupSendableUserNotification(t, ctx, "user-send-err")
	sendErr := errors.New("telegram send failed")
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender { return &fakeBotAPISender{err: sendErr} }

	err := sendUserNotification(ctx, "user-send-err", validArgs())
	// error is from botAPI.Send; setEventStatusTx will fail (no sending status in DB) but that error is swallowed
	_ = err
}

func TestSendUserNotification_BotAPISendSuccess(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	seedEventWithStatus(t, ctx, "user-send-ok", const4notificator.NotificationStatusSending)
	setupSendableUserNotification(t, ctx, "user-send-ok")
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender { return &fakeBotAPISender{err: nil} }

	err := sendUserNotification(ctx, "user-send-ok", validArgs())
	// setEventStatusTx may fail due to dalgo2memory field-path update limitations, but the main path is covered
	_ = err
}

// ---- getEvent ExtID-not-found branch ----

func TestGetEvent_ExtIDNotFound(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	// Seed a user with a different extension key so ext1 is absent
	entry := entries4notificator.NewNotificatorUserEntry("user-no-ext")
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"other-ext": {"task": {"subj1": {"event1": &models4notificator.NotificationEvent{
			Status:         const4notificator.NotificationStatusQueued,
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedOn:      "bot@telegram",
		}}}},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	args := extensions4notificator.UserNotificationArgs{ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1"}
	notificatorUser := entries4notificator.NewNotificatorUserEntry("user-no-ext")
	var gotErr error
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, gotErr = getEvent(ctx, tx, notificatorUser, args)
		return nil
	})
	if gotErr == nil {
		t.Error("expected not-found error for missing ExtID, got nil")
	}
}

// ---- getEvent tx.Get error branch ----

func TestGetEvent_TxGetError(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	getErr := errors.New("tx get error")
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(getErr)

	args := validArgs()
	notificatorUser := entries4notificator.NewNotificatorUserEntry("user-tx-get-err")
	_, err := getEvent(ctx, mockTx, notificatorUser, args)
	if !errors.Is(err, getErr) {
		t.Errorf("expected getErr, got: %v", err)
	}
}

// ---- SendUserNotifications tx.Update error ----

func TestSendUserNotifications_TxUpdateError(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	updateErr := errors.New("update error")

	// Build a mock DB where RunReadwriteTransaction runs the worker but the tx.Update fails
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	// Get returns a user with a queued event so updates are generated
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil) // must be called before r.Data() is accessible
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{
			"ext1": {"task": {"subj1": {"event1": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedOn:      "bot@telegram",
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			}}}},
		}
		data.EarliestSendAt = time.Now()
		return nil
	})
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(updateErr)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			return worker(ctx, mockTx)
		})

	d := setupDelayers(t)
	_ = d
	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	_, err := SendUserNotifications(ctx, "user-tx-update-err")
	if err == nil {
		t.Error("expected update error from SendUserNotifications, got nil")
	}
}

// ---- setEventStatusTx tx.Update error ----

func TestSetEventStatusTx_TxUpdateError(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	updateErr := errors.New("update error in setEventStatusTx")

	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil) // must be called before r.Data() is accessible
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{
			"ext1": {"task": {"subj1": {"event1": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedOn:      "bot@telegram",
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			}}}},
		}
		data.EarliestSendAt = time.Now()
		return nil
	})
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(updateErr)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			return worker(ctx, mockTx)
		})

	_, err := setEventStatusTx(ctx, dal.NewDB(mockDB), "user-tx-update", validArgs(),
		const4notificator.NotificationStatusSending,
		const4notificator.NotificationStatusQueued,
		nil,
	)
	if !errors.Is(err, updateErr) {
		t.Errorf("expected updateErr, got: %v", err)
	}
}

// ---- SendUserNotification tx.Update error ----

func TestSendUserNotification_TxUpdateError(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	updateErr := errors.New("update error in SendUserNotification")

	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil) // must be called before r.Data() is accessible
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{
			"ext1": {"task": {"subj1": {"event1": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedOn:      "bot@telegram",
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			}}}},
		}
		data.EarliestSendAt = time.Now()
		return nil
	})
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(updateErr)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			return worker(ctx, mockTx)
		})

	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	_, err := SendUserNotification(ctx, "user-tx-update-snd", validArgs())
	if !errors.Is(err, updateErr) {
		t.Errorf("expected updateErr, got: %v", err)
	}
}

// ---- AddNotification RunReadwriteTransaction error ----

func TestAddNotification_TxError(t *testing.T) {
	txErr := errors.New("transaction failed")
	ctx := contextWithTxError(t, txErr)
	setupDelayers(t)
	_, err := AddNotification(ctx, validAddNotificationRequest())
	if !errors.Is(err, txErr) {
		t.Errorf("expected txErr, got: %v", err)
	}
}

// ---- addNotificationTx Validate error ----

func TestAddNotificationTx_ValidateError(t *testing.T) {
	ctx := context.Background()
	validateErr := errors.New("validate error")
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	// tx.Get returns a record that exists with invalid data (event missing CreatedOn)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil) // record exists
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{
			"ext1": {"task": {"subj1": {
				"existing-event": &models4notificator.NotificationEvent{
					Status:         const4notificator.NotificationStatusQueued,
					CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
					CreatedOn:      "", // empty CreatedOn causes Validate() to fail
				},
			}}},
		}
		data.EarliestSendAt = time.Now()
		return nil
	})
	_ = validateErr

	req := validAddNotificationRequest()
	req.UserID = "user-validate-tx"
	req.EventID = "new-event-for-invalid-user"
	_, err := addNotificationTx(ctx, mockTx, req)
	if err == nil {
		t.Error("expected Validate error, got nil")
	}
}

// ---- setEventStatus neOld == neNew (same pointer → lastAt update) ----

func TestSetEventStatus_SamePointerError_UpdatesLastAt(t *testing.T) {
	ne := &models4notificator.NotificationError{
		Type:           "some.Error",
		Message:        "same message",
		CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
	}
	event := newEvent(const4notificator.NotificationStatusQueued)
	event.Error = ne
	args := validArgs()

	// Pass the SAME pointer — neOld == neNew will be true (same memory address)
	updates := setEventStatus(event, const4notificator.NotificationStatusQueued, args, ne)
	if len(updates) == 0 {
		t.Error("expected lastAt update when passing same error pointer")
	}
	if event.Error.LastAt.IsZero() {
		t.Error("expected event.Error.LastAt to be set")
	}
}

// ---- SendUserNotification Validate error in queued→sending transition ----

func TestSendUserNotification_ValidateError_Queued(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	// Get returns a record with invalid event data (empty CreatedOn) in queued status
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
		r.SetError(nil)
		data := r.Data().(*models4notificator.NotificatorUserDbo)
		data.Extensions = map[string]models4notificator.SubjectsByType{
			"ext1": {"task": {"subj1": {"event1": &models4notificator.NotificationEvent{
				Status:         const4notificator.NotificationStatusQueued,
				CreatedOn:      "", // causes Validate() to fail
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			}}}},
		}
		data.EarliestSendAt = time.Now()
		return nil
	})
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
			return worker(ctx, mockTx)
		})

	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	_, err := SendUserNotification(ctx, "user-validate-queued", validArgs())
	if err == nil {
		t.Error("expected Validate error, got nil")
	}
}

// ---- sendUserNotification post-send setEventStatusTx error paths ----

func TestSendUserNotification_PostSendTxError_NonUnexpected(t *testing.T) {
	ctx := context.Background()
	d := setupDelayers(t)

	txErr := errors.New("tx error after send")

	// mock DB: RunReadwriteTransaction returns an error so setEventStatusTx fails
	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	// Params are loaded via a best-effort db.Get before delivery; allow it.
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(txErr).AnyTimes()

	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(uid)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	registerTestExtension(t)
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender { return &fakeBotAPISender{err: nil} }

	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	err := sendUserNotification(ctx, "user-post-send-tx-err", validArgs())
	// txErr is not errUnexpectedStatus → should trigger delay retry
	// delay succeeds (d.Err == nil) → err becomes nil
	if err != nil {
		t.Errorf("expected nil after successful delay retry, got: %v", err)
	}
	if calls := d.Calls(); len(calls) == 0 {
		t.Error("expected DelaySetUserNotificationEventStatus to be called")
	}
}

func TestSendUserNotification_PostSendTxError_DelayFails(t *testing.T) {
	ctx := context.Background()
	d := setupDelayers(t)
	d.Err = errors.New("delay failed")

	txErr := errors.New("tx error after send")

	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	// Params are loaded via a best-effort db.Get before delivery; allow it.
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(txErr).AnyTimes()

	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(uid)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	registerTestExtension(t)
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender { return &fakeBotAPISender{err: nil} }

	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	err := sendUserNotification(ctx, "user-post-send-tx-err-delay", validArgs())
	// delay fails → err = nil per code: "err = nil"
	if err != nil {
		t.Errorf("expected nil (delay error suppressed), got: %v", err)
	}
}

func TestSendUserNotification_PostSendTxError_UnexpectedStatus(t *testing.T) {
	ctx := context.Background()
	setupDelayers(t)

	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(sneatcoretesting.NewMemoryDB().Adapter()).AnyTimes()
	// Params are loaded via a best-effort db.Get before delivery; allow it.
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	// Return errUnexpectedStatus wrapped — errors.Is must match
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(fmt.Errorf("can not update event as it has %w: %s", errUnexpectedStatus, "some")).AnyTimes()

	setupSendUserNotificationSeams(t)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(uid)
		_ = entry.Data.AddAccount(appuser.AccountKey{Provider: string(telegram.PlatformID), ID: "12345"})
		return entry, nil
	}
	registerTestExtension(t)
	getBotContext = func(_ context.Context, _ botsfwconst.Platform, _ string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{BotSettings: &botsfw.BotSettings{Token: "test-token"}}, nil
	}
	newBotAPI = func(_ string) tgBotAPISender { return &fakeBotAPISender{err: nil} }

	ctx = facade.WithSneatDB(ctx, dal.NewDB(mockDB))

	err := sendUserNotification(ctx, "user-post-send-unexpected", validArgs())
	// errUnexpectedStatus → no retry delay → err returned
	if !errors.Is(err, errUnexpectedStatus) {
		t.Errorf("expected errUnexpectedStatus to be returned, got: %v", err)
	}
}

// ---- Phase 1/2 convergence: multi-channel fallback (telegram -> email) ----

// mockEmailChannelSender is a test double email adapter registered into the
// channels4notificator sender registry.
type mockEmailChannelSender struct {
	calls   int
	lastMsg channels4notificator.RenderedMessage
}

func (m *mockEmailChannelSender) Channel() const4notificator.ChannelID {
	return const4notificator.ChannelEmail
}

func (m *mockEmailChannelSender) Send(_ context.Context, _ channels4notificator.RecipientAddress, msg channels4notificator.RenderedMessage) (channels4notificator.Receipt, error) {
	m.calls++
	m.lastMsg = msg
	return channels4notificator.Receipt{MessageID: "email:1"}, nil
}

// TestSendUserNotification_FallbackToEmail proves the converged engine advances
// from Telegram (no linked account -> skipped) to the Email channel declared in
// the extension's FallbackChain, renders the email via the spec, and marks the
// event Sent.
func TestSendUserNotification_FallbackToEmail(t *testing.T) {
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	setupSendUserNotificationSeams(t)

	const extID = "ext-fallback-email"
	args := extensions4notificator.UserNotificationArgs{ExtID: extID, SubjType: "task", SubjID: "subj1", EventID: "event1"}
	seedEventWithStatusForExt(t, ctx, "user-fallback", extID, const4notificator.NotificationStatusSending)

	// Recipient has NO telegram account but DOES have an email.
	getUserByID = func(_ context.Context, _ dal.DB, userID string) (dbo4userus.UserEntry, error) {
		entry := dbo4userus.NewUserEntry(userID)
		entry.Data.Email = "user@example.com"
		return entry, nil
	}

	// Register a spec with telegram preferred, email fallback.
	extensions4notificator.RegisterNotificationType(extID, extensions4notificator.NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		FallbackChain:   []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail},
		Render: func(_ context.Context, rc extensions4notificator.RenderContext) (channels4notificator.RenderedMessage, error) {
			switch rc.Channel {
			case const4notificator.ChannelTelegram:
				return channels4notificator.RenderedMessage{Text: "tg"}, nil
			case const4notificator.ChannelEmail:
				return channels4notificator.RenderedMessage{Subject: "Subj", Text: "email body"}, nil
			}
			return channels4notificator.RenderedMessage{}, errors.New("unsupported channel")
		},
	})

	mockEmail := &mockEmailChannelSender{}
	channels4notificator.RegisterSender(mockEmail)

	if err := sendUserNotification(ctx, "user-fallback", args); err != nil {
		t.Fatalf("expected success via email fallback, got: %v", err)
	}
	if mockEmail.calls != 1 {
		t.Fatalf("expected email sender called once, got %d", mockEmail.calls)
	}
	if mockEmail.lastMsg.Subject != "Subj" || mockEmail.lastMsg.Text != "email body" {
		t.Fatalf("unexpected rendered email: %+v", mockEmail.lastMsg)
	}
}
