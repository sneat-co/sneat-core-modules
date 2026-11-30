package extensions4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestUserNotificationArgs_String(t *testing.T) {
	args := UserNotificationArgs{ExtID: "ext1", SubjType: "type1", SubjID: "subj1", EventID: "ev1"}
	s := args.String()
	if s != "ext1.type1.subj1.ev1" {
		t.Fatalf("unexpected String(): %q", s)
	}
}

func TestUserNotificationArgs_Validate(t *testing.T) {
	tests := []struct {
		name    string
		args    UserNotificationArgs
		wantErr bool
	}{
		{"missing extID", UserNotificationArgs{SubjType: "t", SubjID: "s", EventID: "e"}, true},
		{"missing subjType", UserNotificationArgs{ExtID: "ext", SubjID: "s", EventID: "e"}, true},
		{"missing subjID", UserNotificationArgs{ExtID: "ext", SubjType: "t", EventID: "e"}, true},
		{"missing eventID", UserNotificationArgs{ExtID: "ext", SubjType: "t", SubjID: "s"}, true},
		{"valid", UserNotificationArgs{ExtID: "ext", SubjType: "t", SubjID: "s", EventID: "e"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.args.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestUserNotificationArgs_PathHelpers(t *testing.T) {
	args := UserNotificationArgs{ExtID: "ext1", SubjType: "type1", SubjID: "subj1", EventID: "ev1"}

	status := args.StatusFieldPath()
	if len(status) == 0 || status[len(status)-1] != "status" {
		t.Fatalf("StatusFieldPath last element should be 'status', got %v", status)
	}

	errPath := args.ErrorFieldPath()
	if len(errPath) == 0 || errPath[len(errPath)-1] != "error" {
		t.Fatalf("ErrorFieldPath last element should be 'error', got %v", errPath)
	}

	attempt := args.AttemptFieldPath()
	if len(attempt) == 0 || attempt[len(attempt)-1] != "attempt" {
		t.Fatalf("AttemptFieldPath last element should be 'attempt', got %v", attempt)
	}
}

func TestRegisterAndCreateMessageFromBot(t *testing.T) {
	// Reset extensions map for isolation
	extensions = make(map[string]messageFromBotCreator)

	extID := coretypes.ExtID("testExt")
	called := false
	creator := func(ctx context.Context, botID, userID string, args UserNotificationArgs) (botmsg.MessageFromBot, error) {
		called = true
		return botmsg.MessageFromBot{}, nil
	}

	RegisterCreateMessageFromBot(extID, creator)

	args := UserNotificationArgs{ExtID: string(extID), SubjType: "t", SubjID: "s", EventID: "e"}
	_, err := CreateMessageFromBot(context.Background(), "bot1", "user1", args)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Fatal("creator func was not called")
	}
}

func TestCreateMessageFromBot_unregistered(t *testing.T) {
	// Reset extensions map for isolation
	extensions = make(map[string]messageFromBotCreator)

	args := UserNotificationArgs{ExtID: "unknownExt", SubjType: "t", SubjID: "s", EventID: "e"}
	_, err := CreateMessageFromBot(context.Background(), "bot1", "user1", args)
	if err == nil {
		t.Fatal("expected error for unregistered extension")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
}

func TestRegisterCreateMessageFromBot_duplicateLogs(t *testing.T) {
	// Reset extensions map
	extensions = make(map[string]messageFromBotCreator)

	extID := coretypes.ExtID("dupExt")
	creator := func(ctx context.Context, botID, userID string, args UserNotificationArgs) (botmsg.MessageFromBot, error) {
		return botmsg.MessageFromBot{}, errors.New("not implemented")
	}

	// First registration should succeed
	RegisterCreateMessageFromBot(extID, creator)
	// Second registration should log (not panic)
	RegisterCreateMessageFromBot(extID, creator)
}

func TestRegisterCreateMessageFromBot_panicOnEmptyExtension(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic for empty extension")
		}
	}()
	RegisterCreateMessageFromBot("", func(ctx context.Context, botID, userID string, args UserNotificationArgs) (botmsg.MessageFromBot, error) {
		return botmsg.MessageFromBot{}, nil
	})
}

func TestRegisterCreateMessageFromBot_panicOnNilFunc(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic for nil func")
		}
	}()
	RegisterCreateMessageFromBot("someExt", nil)
}
