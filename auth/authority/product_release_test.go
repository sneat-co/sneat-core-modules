// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

func TestAuthorityReadFreshMetadataReleaseRefusesRemovedMembership(t *testing.T) {
	s, db, _, actor, product, bearer, _ := ownedBundleCredential(t)
	contributor(t)
	created, err := s.CreateSpace(context.Background(), actor, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned release fixture", RequestID: "owned-metadata-release"})
	require.NoError(t, err)
	created.Space.Data.Modules = []string{"datatug"}
	put(t, db, created.Space.Key, created.Space.Data)
	member := new(facade4spaceus.CurrentSpaceAccessAuthority)
	var frozen []byte
	require.NoError(t, product.Read(context.Background(), bearer, func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		if err := read.VerifySpaceRealm(created.Space.ID); err != nil {
			return err
		}
		if err := member.VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID()); err != nil {
			return err
		}
		frozen = []byte("owned protected metadata")
		return nil
	}))
	require.NotEmpty(t, frozen)
	// The old reverse user brief deliberately survives. Current Space membership
	// must still be checked by the new release read's owning session.
	created.Space.Data.UserIDs = []string{"ownedothermember"}
	put(t, db, created.Space.Key, created.Space.Data)
	var output bytes.Buffer
	err = product.Read(context.Background(), bearer, func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		if err := read.VerifySpaceRealm(created.Space.ID); err != nil {
			return err
		}
		if err := member.VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID()); err != nil {
			return err
		}
		_, err := output.Write(frozen)
		return err
	})
	require.Equal(t, ErrDenied, err)
	require.Zero(t, output.Len())
}
