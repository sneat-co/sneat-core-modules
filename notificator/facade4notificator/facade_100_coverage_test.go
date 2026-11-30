// Copyright 2026 Sneat.co
package facade4notificator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bots-go-framework/bots-fw/botsfwconst"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/with"
)

func TestMarkAllNotificationsReadCoverage(t *testing.T) {
	ctx := context.Background()
	req := MarkAllNotificationsReadRequest{}
	if err := req.Validate(); err != nil {
		t.Fatalf("expected nil from Validate, got: %v", err)
	}

	// 1. MarkAllNotificationsRead with empty userID
	if err := MarkAllNotificationsRead(ctx, "", req); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}

	// 2. MarkAllNotificationsRead with db error in context
	errCtx := contextWithDBError(t, errors.New("db down"))
	if err := MarkAllNotificationsRead(errCtx, "user1", req); err == nil {
		t.Fatal("expected error with db error in context")
	}

	// 3. Service.MarkAllNotificationsRead with empty userID
	s := NewService(sneatcoretesting.NewMemoryDB())
	if err := s.MarkAllNotificationsRead(ctx, "", req); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}

	// 4. Space-scoped isSpaceMemberFunc error
	prevMember := isSpaceMemberFunc
	t.Cleanup(func() { isSpaceMemberFunc = prevMember })
	isSpaceMemberFunc = func(ctx context.Context, db dal.DB, spaceID, userID string) (bool, error) {
		return false, errors.New("space member lookup failed")
	}
	spaceReq := MarkAllNotificationsReadRequest{SpaceID: "space1"}
	if err := s.MarkAllNotificationsRead(ctx, "user1", spaceReq); err == nil {
		t.Fatal("expected error from space member lookup")
	}
}

func TestMarkNotificationReadCoverage(t *testing.T) {
	ctx := context.Background()
	s := NewService(sneatcoretesting.NewMemoryDB())

	// 1. Empty userID
	if err := MarkNotificationRead(ctx, "", MarkNotificationReadRequest{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}
	if err := s.MarkNotificationRead(ctx, "", MarkNotificationReadRequest{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}

	// 2. Request validation error
	invalidReq := MarkNotificationReadRequest{ID: ""}
	if err := MarkNotificationRead(ctx, "u1", invalidReq); err == nil {
		t.Fatal("expected validation error")
	}
	if err := s.MarkNotificationRead(ctx, "u1", invalidReq); err == nil {
		t.Fatal("expected validation error")
	}

	// 3. DB error in context
	errCtx := contextWithDBError(t, errors.New("db down"))
	validReq := MarkNotificationReadRequest{ID: "n1"}
	if err := MarkNotificationRead(errCtx, "u1", validReq); err == nil {
		t.Fatal("expected error for db error in context")
	}

	// 4. isSpaceMemberFunc error
	prevMember := isSpaceMemberFunc
	t.Cleanup(func() { isSpaceMemberFunc = prevMember })
	isSpaceMemberFunc = func(ctx context.Context, db dal.DB, spaceID, userID string) (bool, error) {
		return false, errors.New("member check failed")
	}
	if err := s.MarkNotificationRead(ctx, "u1", MarkNotificationReadRequest{ID: "n1", SpaceID: "s1"}); err == nil {
		t.Fatal("expected error from member check")
	}
}

type mockExistsFalseDB struct {
	dal.DB
}

func (m mockExistsFalseDB) Get(_ context.Context, r record.Record) error {
	r.SetError(record.ErrRecordNotFound)
	return nil
}

func TestIsSpaceMemberDefaultFunc(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	// 1. Default isSpaceMemberFunc with nonexistent space
	if _, err := isSpaceMemberFunc(ctx, db, "nonexistent", "user1"); err == nil {
		t.Fatal("expected error for nonexistent space")
	}

	// 2. Default isSpaceMemberFunc with record not existing (line 46-47)
	if _, err := isSpaceMemberFunc(ctx, mockExistsFalseDB{db}, "nonexistent", "user1"); err == nil {
		t.Fatal("expected error for record not exists")
	}

	// 3. Default isSpaceMemberFunc with existing space (line 49)
	space := dbo4spaceus.NewSpaceEntry("s1")
	space.Data.Type = coretypes.SpaceTypePersonal
	space.Data.Status = dbmodels.StatusActive
	space.Data.Title = "Space 1"
	space.Data.Version = 1
	space.Data.CreatedBy = "user1"
	space.Data.CreatedAt = time.Now()
	space.Data.UpdatedBy = "user1"
	space.Data.UpdatedAt = time.Now()
	space.Data.UserIDs = []string{"user1"}
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}); err != nil {
		t.Fatal(err)
	}
	isMember, err := isSpaceMemberFunc(ctx, db, "s1", "user1")
	if err != nil || !isMember {
		t.Fatalf("expected isMember=true, got %v, err=%v", isMember, err)
	}
	isMember, err = isSpaceMemberFunc(ctx, db, "s1", "other")
	if err != nil || isMember {
		t.Fatalf("expected isMember=false, got %v, err=%v", isMember, err)
	}
}

func TestGetSpaceMemberUserIDsDefaultFunc(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	// 1. Default getSpaceMemberUserIDs with nonexistent space
	if _, err := getSpaceMemberUserIDs(ctx, db, "nonexistent"); err == nil {
		t.Fatal("expected error for nonexistent space")
	}

	// 2. Default getSpaceMemberUserIDs with record not existing (line 79-81)
	if _, err := getSpaceMemberUserIDs(ctx, mockExistsFalseDB{db}, "nonexistent"); err == nil {
		t.Fatal("expected error for record not exists")
	}

	// 3. Default getSpaceMemberUserIDs with existing space (line 82)
	space := dbo4spaceus.NewSpaceEntry("s1")
	space.Data.Type = coretypes.SpaceTypePersonal
	space.Data.Status = dbmodels.StatusActive
	space.Data.Title = "Space 1"
	space.Data.Version = 1
	space.Data.CreatedBy = "user1"
	space.Data.CreatedAt = time.Now()
	space.Data.UpdatedBy = "user1"
	space.Data.UpdatedAt = time.Now()
	space.Data.UserIDs = []string{"user1"}
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}); err != nil {
		t.Fatal(err)
	}
	members, err := getSpaceMemberUserIDs(ctx, db, "s1")
	if err != nil || len(members) != 1 || members[0] != "user1" {
		t.Fatalf("expected members=[user1], got %v, err=%v", members, err)
	}
}

func TestNotifyCoverage(t *testing.T) {
	ctx := context.Background()
	s := NewService(sneatcoretesting.NewMemoryDB())

	// 1. Validation error
	if _, err := Notify(ctx, Notification{}); err == nil {
		t.Fatal("expected error for invalid notification")
	}
	if _, err := s.Notify(ctx, Notification{}); err == nil {
		t.Fatal("expected error for invalid notification")
	}

	// 2. DB error in context (line 102)
	extensions4notificator.RegisterNotificationType("test_notify", extensions4notificator.NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		Render: func(_ context.Context, _ extensions4notificator.RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{Text: "test"}, nil
		},
	})
	validN := Notification{
		Extension:   "test_notify",
		SubjectKind: "task",
		SubjectID:   "d1",
		EventID:     "created",
		UserID:      "u1",
	}
	errCtx := contextWithDBError(t, errors.New("db down"))
	if _, err := Notify(errCtx, validN); err == nil {
		t.Fatal("expected error for db error in context")
	}

	// 3. addNotificationFunc error (line 153)
	prevAdd := addNotificationFunc
	t.Cleanup(func() { addNotificationFunc = prevAdd })
	addNotificationFunc = func(ctx context.Context, service *Service, request AddNotificationRequest) (entries4notificator.NotificatorUserEntry, error) {
		return entries4notificator.NotificatorUserEntry{}, errors.New("add failed")
	}
	if _, err := s.Notify(ctx, validN); err == nil {
		t.Fatal("expected joined error from addNotificationFunc")
	}
}

func TestPreferencesCoverage(t *testing.T) {
	ctx := context.Background()
	s := NewService(sneatcoretesting.NewMemoryDB())

	// 1. GetNotificationPreferences empty userID
	if _, err := GetNotificationPreferences(ctx, ""); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}
	if _, err := s.GetNotificationPreferences(ctx, ""); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}

	// 2. GetNotificationPreferences db error in context
	errCtx := contextWithDBError(t, errors.New("db down"))
	if _, err := GetNotificationPreferences(errCtx, "u1"); err == nil {
		t.Fatal("expected error for db error in context")
	}

	// 3. SaveNotificationPreferences empty userID
	if err := SaveNotificationPreferences(ctx, "", prefs4notificator.NotificationPreferences{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}
	if err := s.SaveNotificationPreferences(ctx, "", prefs4notificator.NotificationPreferences{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got: %v", err)
	}

	// 4. SaveNotificationPreferences invalid preferences
	invalidPrefs := prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{""},
	}
	if err := SaveNotificationPreferences(ctx, "u1", invalidPrefs); err == nil {
		t.Fatal("expected validation error")
	}
	if err := s.SaveNotificationPreferences(ctx, "u1", invalidPrefs); err == nil {
		t.Fatal("expected validation error")
	}

	// 5. SaveNotificationPreferences db error in context
	if err := SaveNotificationPreferences(errCtx, "u1", prefs4notificator.NotificationPreferences{}); err == nil {
		t.Fatal("expected error for db error in context")
	}
}

func TestAddNotificationCoverage(t *testing.T) {
	ctx := context.Background()
	s := NewService(sneatcoretesting.NewMemoryDB())

	// 1. Validate error
	if _, err := s.AddNotification(ctx, AddNotificationRequest{}); err == nil {
		t.Fatal("expected validation error")
	}
}

type failDB struct{ dal.DB }

func (failDB) RunReadwriteTransaction(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return errors.New("simulated tx failure")
}

func TestMarkNotificationMutedAndDefer(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	args := extensions4notificator.UserNotificationArgs{
		ExtID:    "debtus",
		SubjType: "debt",
		SubjID:   "d1",
		EventID:  "created",
	}

	// 1. markNotificationMuted with failDB (logs warning, returns nil)
	if err := markNotificationMuted(ctx, failDB{DB: db}, "u1", args, "test mute"); err != nil {
		t.Fatalf("expected nil from markNotificationMuted, got: %v", err)
	}

	// 2. deferNotificationForQuietHours with until in the past (delay <= 0 branch)
	past := time.Now().Add(-time.Hour)
	// failDB triggers setEventStatusTx error
	if err := deferNotificationForQuietHours(ctx, failDB{DB: db}, "u1", args, past); err == nil {
		t.Fatal("expected error from setEventStatusTx")
	}
}

func TestTeeInAppInboxCoverage(t *testing.T) {
	ctx := context.Background()
	args := extensions4notificator.UserNotificationArgs{}
	prefs := prefs4notificator.NotificationPreferences{}

	// 1. resolveErr != nil
	resolveFail := func(ch const4notificator.ChannelID) (channels4notificator.RecipientAddress, bool, error) {
		return channels4notificator.RecipientAddress{}, false, errors.New("resolve failed")
	}
	teeInAppInbox(ctx, prefs, resolveFail, nil, nil, "u1", args)

	// 2. ok == false
	resolveNotOk := func(ch const4notificator.ChannelID) (channels4notificator.RecipientAddress, bool, error) {
		return channels4notificator.RecipientAddress{}, false, nil
	}
	teeInAppInbox(ctx, prefs, resolveNotOk, nil, nil, "u1", args)

	// 3. hasSender == false
	resolveOk := func(ch const4notificator.ChannelID) (channels4notificator.RecipientAddress, bool, error) {
		return channels4notificator.RecipientAddress{}, true, nil
	}
	renderOk := func(ch const4notificator.ChannelID, addr channels4notificator.RecipientAddress) (channels4notificator.RenderedMessage, error) {
		return channels4notificator.RenderedMessage{}, nil
	}
	getSenderNone := func(ch const4notificator.ChannelID) (channels4notificator.ChannelSender, bool) {
		return nil, false
	}
	teeInAppInbox(ctx, prefs, resolveOk, renderOk, getSenderNone, "u1", args)

	// 4. sender.Send returns error
	errSender := &stubSender{sendErr: errors.New("inbox write error")}
	getSenderErr := func(ch const4notificator.ChannelID) (channels4notificator.ChannelSender, bool) {
		return errSender, true
	}
	teeInAppInbox(ctx, prefs, resolveOk, renderOk, getSenderErr, "u1", args)
}

type stubSender struct {
	sendErr error
}

func (s *stubSender) Channel() const4notificator.ChannelID { return const4notificator.ChannelInApp }
func (s *stubSender) Send(ctx context.Context, addr channels4notificator.RecipientAddress, msg channels4notificator.RenderedMessage) (channels4notificator.Receipt, error) {
	return channels4notificator.Receipt{}, s.sendErr
}

func TestSetNotificationEventStatusValidation(t *testing.T) {
	s := NewService(sneatcoretesting.NewMemoryDB())
	// empty userID
	_, err := s.SetNotificationEventStatus(context.Background(), "", extensions4notificator.UserNotificationArgs{}, const4notificator.NotificationStatusSent, const4notificator.NotificationStatusSending, 1, nil)
	if err == nil {
		t.Fatal("expected validation error for empty userID")
	}
}

func TestDefaultSeamsCoverage(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	// 1. sendUserNotificationFunc
	s := NewService(db)
	_ = sendUserNotificationFunc(ctx, s, "u1", extensions4notificator.UserNotificationArgs{})

	// 2. getUserByID
	_, _ = getUserByID(ctx, db, "u1")

	// 3. getBotContext
	func() {
		defer func() { _ = recover() }()
		_, _ = getBotContext(ctx, botsfwconst.PlatformTelegram, "bot1")
	}()

	// 4. newBotAPI
	api := newBotAPI("token123")
	if api == nil {
		t.Fatal("expected non-nil bot API")
	}
}

func TestDeferNotificationForQuietHoursSuccessAndFail(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)
	seedEventWithStatusForExt(t, ctx, "u1", "ext1", const4notificator.NotificationStatusSending)
	args := extensions4notificator.UserNotificationArgs{
		ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1",
	}

	// 1. With delayers returning error: DelaySendUserNotification fails (line 728)
	d := setupDelayers(t)
	d.Err = errors.New("delayer failed")
	until := time.Now().Add(time.Hour)
	err := deferNotificationForQuietHours(ctx, db, "u1", args, until)
	if err == nil {
		t.Fatal("expected error when delayer fails")
	}

	// 2. With delayers succeeding: success (lines 730-731)
	d.Err = nil
	seedEventWithStatusForExt(t, ctx, "u1", "ext1", const4notificator.NotificationStatusSending)
	err = deferNotificationForQuietHours(ctx, db, "u1", args, until)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 3. Mark notification muted success
	seedEventWithStatusForExt(t, ctx, "u1", "ext1", const4notificator.NotificationStatusSending)
	err = markNotificationMuted(ctx, db, "u1", args, "muted test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNotifySpaceMemberError(t *testing.T) {
	ctx := context.Background()
	s := NewService(sneatcoretesting.NewMemoryDB())
	prevMembers := getSpaceMemberUserIDs
	t.Cleanup(func() { getSpaceMemberUserIDs = prevMembers })
	getSpaceMemberUserIDs = func(ctx context.Context, db dal.DB, spaceID string) ([]string, error) {
		return nil, errors.New("cannot get space members")
	}
	validSpaceN := Notification{
		Extension:   "debtus",
		SubjectKind: "task",
		SubjectID:   "subj1",
		EventID:     "event1",
		SpaceID:     "s1",
	}
	if _, err := s.Notify(ctx, validSpaceN); err == nil {
		t.Fatal("expected error when getSpaceMemberUserIDs fails")
	}
}

func TestAddNotificationEarliestSendAtZero(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	s := NewService(db)
	setupDelayers(t)

	// Seed user with existing event "e_pending"
	entry := entries4notificator.NewNotificatorUserEntry("u_zero")
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {
			"subj": {
				"s1": {
					"e_pending": &models4notificator.NotificationEvent{
						Status: const4notificator.NotificationStatusSent,
					},
				},
			},
		},
	}
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	})

	req := AddNotificationRequest{
		UserID:                   "u_zero",
		Extension:                "ext1",
		SubjectKind:              "subj",
		SubjectID:                "s1",
		EventID:                  "e_new",
		CreatedOn:                "bot@telegram",
		CreateAt:                 time.Now(),
		IgnoreForPendingEventIDs: []string{"e_pending"},
	}
	_, err := s.AddNotification(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
}

func TestSendUserNotificationsNotBeforeAfterNow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)
	s := NewService(db)
	setupDelayers(t)

	entry := entries4notificator.NewNotificatorUserEntry("u_future")
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"ext1": {
			"task": {
				"s1": {
					"e1": &models4notificator.NotificationEvent{
						Status:         const4notificator.NotificationStatusDelayed,
						CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
						CreatedOn:      "bot@telegram",
						NotBefore:      time.Now().Add(24 * time.Hour),
					},
				},
			},
		},
	}
	entry.Data.EarliestSendAt = time.Now()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	_, err := s.SendUserNotifications(ctx, "u_future")
	if err != nil {
		t.Fatal(err)
	}
}

type failRWDB struct {
	dal.DB
	fail bool
}

func (f *failRWDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	if f.fail {
		return errors.New("tx failed")
	}
	return f.DB.RunReadwriteTransaction(ctx, worker, options...)
}

func TestSendUserNotificationPreferencesBranches(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)
	s := NewService(db)
	setupDelayers(t)

	origGetUser := getUserByID
	t.Cleanup(func() { getUserByID = origGetUser })
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		return dbo4userus.NewUserEntry(uid), nil
	}

	args := extensions4notificator.UserNotificationArgs{
		ExtID: "ext1", SubjType: "task", SubjID: "subj1", EventID: "event1",
	}

	// 1. getPreferencesFunc returns error (line 391)
	prevPrefs := getPreferencesFunc
	t.Cleanup(func() { getPreferencesFunc = prevPrefs })
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{}, errors.New("prefs read failed")
	}
	seedEventWithStatusForExt(t, ctx, "u_pref_err", "ext1", const4notificator.NotificationStatusSending)
	_ = s.sendUserNotification(ctx, "u_pref_err", args)

	// 2. prefs.IsMuted == true (line 397)
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{
			MutedTypes: []string{prefs4notificator.MuteKey("ext1", "task", "event1")},
		}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_muted", "ext1", const4notificator.NotificationStatusSending)
	err := s.sendUserNotification(ctx, "u_muted", args)
	if err != nil {
		t.Fatalf("expected nil for muted event, got: %v", err)
	}

	// 3. prefs.QuietHoursDeferral == true (line 405)
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{
			QuietHours: &prefs4notificator.QuietHours{
				StartMinute: 0,
				EndMinute:   1439,
			},
		}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_quiet", "ext1", const4notificator.NotificationStatusSending)
	err = s.sendUserNotification(ctx, "u_quiet", args)
	if err != nil {
		t.Fatalf("expected nil for quiet hours deferred, got: %v", err)
	}

	// 4. All channels opted out (line 528)
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{
			DisabledChannels: []const4notificator.ChannelID{
				const4notificator.ChannelTelegram,
				const4notificator.ChannelEmail,
				const4notificator.ChannelInApp,
			},
		}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_all_optout", "ext1", const4notificator.NotificationStatusSending)
	err = s.sendUserNotification(ctx, "u_all_optout", args)
	if err != nil {
		t.Fatalf("expected nil for all channels opted out, got: %v", err)
	}

	// 5. Partial channel filter (line 531)
	dummyRender := func(_ context.Context, _ extensions4notificator.RenderContext) (channels4notificator.RenderedMessage, error) {
		return channels4notificator.RenderedMessage{}, nil
	}
	extensions4notificator.RegisterNotificationType("multi_chan", extensions4notificator.NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail},
		Render:          dummyRender,
	})
	multiArgs := extensions4notificator.UserNotificationArgs{
		ExtID: "multi_chan", SubjType: "task", SubjID: "subj1", EventID: "event1",
	}
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{
			DisabledChannels: []const4notificator.ChannelID{
				const4notificator.ChannelEmail,
			},
		}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_partial_optout", "multi_chan", const4notificator.NotificationStatusSending)
	_ = s.sendUserNotification(ctx, "u_partial_optout", multiArgs)

	// 6. GetAccounts error on telegram address resolution (line 436)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		u := dbo4userus.NewUserEntry(uid)
		u.Data.Accounts = []string{"telegram:a:b:c"}
		return u, nil
	}
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		return prefs4notificator.NotificationPreferences{}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_bad_acct", "ext1", const4notificator.NotificationStatusSending)
	_ = s.sendUserNotification(ctx, "u_bad_acct", args)

	// 7. ChannelEmail with empty email (line 451) and unknown channel (line 473)
	extensions4notificator.RegisterNotificationType("other_chan", extensions4notificator.NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelEmail, "unknown_channel"},
		Render:          dummyRender,
	})
	otherArgs := extensions4notificator.UserNotificationArgs{
		ExtID: "other_chan", SubjType: "task", SubjID: "subj1", EventID: "event1",
	}
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		u := dbo4userus.NewUserEntry(uid)
		u.Data.Email = ""
		return u, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_other_chan", "other_chan", const4notificator.NotificationStatusSending)
	_ = s.sendUserNotification(ctx, "u_other_chan", otherArgs)

	// 8. setEventStatusTx failure on !delivered (line 569-571)
	failDB := &failRWDB{DB: db}
	sFail := NewService(failDB)
	getUserByID = func(_ context.Context, _ dal.DB, uid string) (dbo4userus.UserEntry, error) {
		return dbo4userus.NewUserEntry(uid), nil
	}
	getPreferencesFunc = func(ctx context.Context, db dal.DB, userID string) (prefs4notificator.NotificationPreferences, error) {
		failDB.fail = true
		return prefs4notificator.NotificationPreferences{}, nil
	}
	seedEventWithStatusForExt(t, ctx, "u_fail_tx", "ext1", const4notificator.NotificationStatusSending)
	err = sFail.sendUserNotification(ctx, "u_fail_tx", args)
	if err == nil {
		t.Fatal("expected error when setEventStatusTx fails on !delivered")
	}
}
