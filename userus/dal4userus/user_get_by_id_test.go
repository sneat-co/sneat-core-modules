package dal4userus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"go.uber.org/mock/gomock"
)

// TestGetUsersByIDs_returnsRequestedUsers is the proving test for the bug where
// GetUsersByIDs fetched records into a local appUsers slice but never assigned
// it to the named return `users`, so the function always returned a nil slice
// with a nil error - a silent empty result, not a crash.
//
// It intentionally asserts on the CONTENT of the returned slice (IDs and data
// loaded from the mock store), not merely that err == nil, because "no error"
// is exactly the assertion that let this ship.
func TestGetUsersByIDs_returnsRequestedUsers(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockBackend := mock_dal.NewMockBackend(ctrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()

	mockBackend.EXPECT().
		GetMulti(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, rec := range records {
				id, _ := rec.Key().ID.(string)
				dbo, ok := rec.Data().(*dbo4userus.UserDbo)
				if !ok {
					t.Fatalf("record data is not *dbo4userus.UserDbo: %T", rec.Data())
				}
				dbo.Email = id + "@example.com"
				rec.SetError(nil) // marks the record as found/loaded
			}
			return nil
		})

	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(mockBackend))

	userIDs := []string{"user1", "user2"}

	users, err := GetUsersByIDs(ctx, userIDs)
	if err != nil {
		t.Fatalf("GetUsersByIDs() returned unexpected error: %v", err)
	}

	if len(users) != len(userIDs) {
		t.Fatalf("GetUsersByIDs() returned %d users, want %d (users=%+v)", len(users), len(userIDs), users)
	}

	for i, wantID := range userIDs {
		if got := users[i].ID; got != wantID {
			t.Errorf("users[%d].ID = %q, want %q", i, got, wantID)
		}
		wantEmail := wantID + "@example.com"
		if got := users[i].Data.Email; got != wantEmail {
			t.Errorf("users[%d].Data.Email = %q, want %q", i, got, wantEmail)
		}
	}
}

// TestGetUsersByIDs_emptyInput confirms the early-return-on-empty-input path
// (unaffected by the named-return bug, but worth pinning down since it's the
// other exit point of the function).
func TestGetUsersByIDs_emptyInput(t *testing.T) {
	users, err := GetUsersByIDs(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetUsersByIDs(nil) returned unexpected error: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("GetUsersByIDs(nil) = %+v, want empty", users)
	}
}
