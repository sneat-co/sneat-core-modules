package contract4spaceus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// ReadSessionAccessAuthority is additive to AccessAuthority. It uses ONLY the
// supplied read session, including when that session is the owning command's
// transaction. Every invocation reads current records again; there is no cached
// grant, reservation, nested transaction, write, or fallback to a context DB.
//
// Trusted adapters authenticate the manager separately. A target user ID selects
// membership evidence; checking it does not authenticate or impersonate that
// user. Modules and required canonical roles come from server configuration.
type ReadSessionAccessAuthority interface {
	// VerifyActiveOrdinarySpaceInSession requires an active ordinary shared
	// Space with the exact enabled module marker, without checking a user.
	VerifyActiveOrdinarySpaceInSession(context.Context, dal.ReadSession, coretypes.SpaceID, string) error

	// VerifyCurrentMemberInSession additionally requires an active, unmerged
	// user on both the Space's userIDs and the user's reverse Space index/brief.
	// Membership does not imply any particular role or product entitlement.
	VerifyCurrentMemberInSession(context.Context, dal.ReadSession, coretypes.SpaceID, string, string) error

	// AuthorizeCurrentRolesInSession additionally requires at least one supplied
	// canonical Core role in that user's current Space brief. This is distinct
	// from target membership and does not assign or translate roles.
	AuthorizeCurrentRolesInSession(context.Context, dal.ReadSession, coretypes.SpaceID, string, string, []string) error
}
