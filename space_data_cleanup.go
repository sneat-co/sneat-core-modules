package sneat_core_modules

import (
	"github.com/sneat-co/sneat-core-modules/auth/const4auth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dal4sso"
	"github.com/sneat-co/sneat-core-modules/generic/const4generic"
	"github.com/sneat-co/sneat-core-modules/invitus/const4invitus"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// coreSpaceDataCleanupParticipants is what every module of this repository
// declares about its Space data:
//   - linkage cleans an empty spaces/{id}/ext/linkage and refuses while links
//     remain (they are mirrored on the other Space);
//   - sso refuses while spaces/{id}/ext/sso exists (global domain/host routes
//     point at the Space);
//   - spaceus refuses while history lineage or system child receipt records
//     exist under spaces/{id}/ext/spaceus;
//   - windows refuses while window, grant or subject records exist;
//   - the rest store nothing under spaces/{id}: invites are root records kept
//     as audit history, user briefs and Core's own records are cleaned by
//     DeleteSpace itself.
func coreSpaceDataCleanupParticipants() map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant {
	return map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant{
		const4auth.ExtensionID:     contract4spaceus.NoSpaceData(),
		const4oauth.ExtensionID:    contract4spaceus.NoSpaceData(),
		const4sso.ExtensionID:      dal4sso.SpaceDataCleanupParticipant(),
		const4generic.ExtensionID:  contract4spaceus.NoSpaceData(),
		const4invitus.ExtensionID:  contract4spaceus.NoSpaceData(),
		const4linkage.ExtensionID:  facade4linkage.SpaceDataCleanupParticipant(),
		const4spaceus.ExtensionID:  facade4spaceus.SpaceDataCleanupParticipant(),
		const4userus.ExtensionID:   contract4spaceus.NoSpaceData(),
		const4windowus.ExtensionID: dal4windowus.SpaceDataCleanupParticipant(),
	}
}

// RegisterCoreSpaceDataCleanup registers a Space-data cleanup participant (or
// the no-data declaration) for every module of this repository, and requires
// each of them on every Space deletion whether or not the host loads its
// extension. CoreExtensionsWithOptions calls it.
//
// The host must still call facade4spaceus.DeclareHostExtensions with every
// extension it registers; modules from other repositories (contactus, listus,
// assetus, calendarius, budgetus, datatug, ...) must register their own.
func RegisterCoreSpaceDataCleanup() {
	for moduleID, participant := range coreSpaceDataCleanupParticipants() {
		facade4spaceus.RegisterSpaceDataCleanupParticipant(moduleID, participant)
		facade4spaceus.RequireSpaceDataCleanup(moduleID)
	}
}
