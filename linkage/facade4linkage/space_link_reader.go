package facade4linkage

import (
	"context"
	"errors"

	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// SpaceLinkReader is the production read-only implementation of the stable
// generic Linkage contract. It can prove only an exact existing edge; whether
// that edge is official or trusted remains an owning product's policy.
type SpaceLinkReader struct{}

var _ contract4linkage.DirectedSpaceLinkReader = (*SpaceLinkReader)(nil)

func NewSpaceLinkReader() *SpaceLinkReader { return new(SpaceLinkReader) }

// HasDirectedSpaceLink verifies both reciprocal endpoint records. Linkage's
// durable representation has one exact role pair per edge; legacy records
// with mixed roles fail closed rather than accidentally proving a new pair.
func (*SpaceLinkReader) HasDirectedSpaceLink(ctx context.Context, link contract4linkage.DirectedSpaceLink) (bool, error) {
	if err := validateDirectedLink(link); err != nil {
		return false, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return false, err
	}
	source := newSpaceLinkageReaderRecord(link.SourceSpaceID)
	target := newSpaceLinkageReaderRecord(link.TargetSpaceID)
	if err = db.GetMulti(ctx, []dalrecord.Record{source.record, target.record}); err != nil {
		if dalrecord.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !source.record.Exists() || !target.record.Exists() || source.data.Validate() != nil || target.data.Validate() != nil {
		return false, nil
	}
	return hasExactLinkEndpoint(source.data, link.TargetSpaceID, link.Roles.Source, link.Roles.Target) &&
		hasExactLinkEndpoint(target.data, link.SourceSpaceID, link.Roles.Target, link.Roles.Source), nil
}

type spaceLinkageReaderRecord struct {
	record dalrecord.Record
	data   *dbo4linkage.WithRelatedAndIDs
}

func newSpaceLinkageReaderRecord(spaceID coretypes.SpaceID) spaceLinkageReaderRecord {
	key := dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID)
	data := new(dbo4linkage.WithRelatedAndIDs)
	return spaceLinkageReaderRecord{record: dalrecord.NewRecordWithData(key, data), data: data}
}

func hasExactLinkEndpoint(
	data *dbo4linkage.WithRelatedAndIDs,
	relatedSpaceID coretypes.SpaceID,
	thisRole, relatedRole dbo4linkage.RelationshipRoleID,
) bool {
	edge := dbo4linkage.GetRelatedItemByRef(data.Related, NewLinkedSpaceItemRef(relatedSpaceID), false)
	return edge != nil && len(edge.RolesToItem) == 1 && len(edge.RolesOfItem) == 1 &&
		edge.RolesToItem[thisRole] != nil && edge.RolesOfItem[relatedRole] != nil
}

func validateDirectedLink(link contract4linkage.DirectedSpaceLink) error {
	if link.SourceSpaceID == "" || link.TargetSpaceID == "" || link.SourceSpaceID == link.TargetSpaceID {
		return errors.New("directed Space link requires two different Space IDs")
	}
	if err := dbo4spaceus.ValidateSpaceID(link.SourceSpaceID); err != nil {
		return err
	}
	if err := dbo4spaceus.ValidateSpaceID(link.TargetSpaceID); err != nil {
		return err
	}
	if err := link.Roles.Validate(); err != nil {
		return err
	}
	return nil
}
