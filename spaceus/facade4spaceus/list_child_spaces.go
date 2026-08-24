package facade4spaceus

import (
	"reflect"
	"sort"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ListChildSpaces returns briefs of the Spaces whose ParentSpaceID is the given
// Space — e.g. a club's teams. Membership of the PARENT is the read privilege:
// GetSpace rejects callers who are not members, and child briefs (title + type)
// are exactly what the parent's own members page already shows.
func ListChildSpaces(ctx facade.ContextWithUser, spaceID coretypes.SpaceID) ([]dto4spaceus.ChildSpaceBrief, error) {
	if _, err := GetSpace(ctx, spaceID); err != nil {
		return nil, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	query := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
		NewQuery().
		WhereField("parentSpaceID", dal.Equal, string(spaceID)).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, new(dbo4spaceus.SpaceDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return nil, err
	}
	spaces := make([]dto4spaceus.ChildSpaceBrief, 0, len(records))
	for _, rec := range records {
		dbo := rec.Data().(*dbo4spaceus.SpaceDbo)
		spaces = append(spaces, dto4spaceus.ChildSpaceBrief{
			ID:    coretypes.SpaceID(rec.Key().ID.(string)),
			Title: dbo.Title,
			Type:  dbo.Type,
		})
	}
	sort.Slice(spaces, func(i, j int) bool { return spaces[i].Title < spaces[j].Title })
	return spaces, nil
}
