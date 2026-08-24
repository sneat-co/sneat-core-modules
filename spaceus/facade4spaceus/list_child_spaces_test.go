package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func seedSpace(t *testing.T, db dal.DB, id, title string, spaceType coretypes.SpaceType, parentID string, userIDs []string) {
	t.Helper()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = spaceType
	dbo.Title = title
	dbo.ParentSpaceID = parentID
	dbo.UserIDs = userIDs
	dbo.Status = dbmodels.StatusActive
	dbo.CreatedAt = time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	dbo.CreatedBy = "seed"
	dbo.IncreaseVersion(dbo.CreatedAt, "seed")
	entry := dbo4spaceus.NewSpaceEntryWithDbo(coretypes.SpaceID(id), dbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed space %s: %v", id, err)
	}
}

func childSpacesCtx(db dal.DB, dbErr error, userID string) facade.ContextWithUser {
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return db, dbErr })
	return facade.NewContextWithUserID(ctx, userID)
}

func TestListChildSpaces_ReturnsChildrenSortedByTitle(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, "club1", "Limerick Celtics", coretypes.SpaceTypeClub, "", []string{"u1"})
	seedSpace(t, db, "teamB", "Girls U16", coretypes.SpaceTypeClub, "club1", []string{"u2"})
	seedSpace(t, db, "teamA", "Girls U14", coretypes.SpaceTypeClub, "club1", []string{"u2"})
	seedSpace(t, db, "other", "Another club's team", coretypes.SpaceTypeClub, "club2", []string{"u2"})

	got, err := ListChildSpaces(childSpacesCtx(db, nil, "u1"), "club1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 children, got %d: %+v", len(got), got)
	}
	if got[0].Title != "Girls U14" || got[1].Title != "Girls U16" {
		t.Fatalf("not sorted by title: %+v", got)
	}
	if got[0].ID != "teamA" || got[0].Type != coretypes.SpaceTypeClub {
		t.Fatalf("wrong brief: %+v", got[0])
	}
}

func TestListChildSpaces_NoChildrenIsEmptyNotNil(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, "club1", "Limerick Celtics", coretypes.SpaceTypeClub, "", []string{"u1"})

	got, err := ListChildSpaces(childSpacesCtx(db, nil, "u1"), "club1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("want empty non-nil slice, got %#v", got)
	}
}

func TestListChildSpaces_NonMemberIsUnauthorized(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, "club1", "Limerick Celtics", coretypes.SpaceTypeClub, "", []string{"u1"})
	seedSpace(t, db, "teamA", "Girls U14", coretypes.SpaceTypeClub, "club1", []string{"u1"})

	if _, err := ListChildSpaces(childSpacesCtx(db, nil, "intruder"), "club1"); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized for non-member, got %v", err)
	}
}

func TestListChildSpaces_DBError(t *testing.T) {
	if _, err := ListChildSpaces(childSpacesCtx(nil, errors.New("no db"), "u1"), "club1"); err == nil {
		t.Fatal("want db error")
	}
}
