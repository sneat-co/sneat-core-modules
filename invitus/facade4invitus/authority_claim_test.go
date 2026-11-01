// Copyright 2026 Sneat.app

package facade4invitus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAuthorityClaimNilCurrentVerifierFailsBeforeUserReadOrMutation(t *testing.T) {
	session := newTakeoverSession(false)
	session.storedInvite = takeoverInvite()
	previous := contactusAccess
	t.Cleanup(func() { RegisterContactusAccess(previous) })
	RegisterContactusAccess(&fakeClaimContactusAccess{tx: mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), session: session})
	_, err := ClaimPersonalInviteWithOptions(facade.NewContextWithUserID(context.Background(), takeoverAttackerUID), ClaimPersonalInviteRequest{
		SpaceRequest:       dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{Operation: InviteClaimOperationAccept, InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin}},
	}, RequireCurrentClaimAuthority(nil))
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Empty(t, session.spaceUpdates)
	require.Empty(t, session.spaceModuleUpdates)
}
