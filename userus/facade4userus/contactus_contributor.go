package facade4userus

import (
	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ContactusCountryPendingUpdate is a single record update collected during
// the read phase of a country change (see ContactusCountryUpdater), to be
// applied later during the write phase.
type ContactusCountryPendingUpdate struct {
	Key     *dalrecord.Key
	Updates []update.Update
}

// ContactusCountryUpdater updates the user's contact country within a space.
// It is implemented and registered by the contactus module so that userus does
// not depend on contactus DAL types directly.
//
// The update is split into a read phase and a write phase because
// SetUserCountry loops over every space a user belongs to inside a single
// Firestore transaction, and Firestore requires ALL reads in a transaction
// to happen before ANY write - a method that both reads and writes cannot
// safely be called once per space in that loop (space 2's reads would land
// after space 1's writes and Firestore rejects the whole transaction).
// Callers must run CollectUserContactCountryUpdates for every space first,
// then call ApplyUserContactCountryUpdates once with everything collected.
type ContactusCountryUpdater interface {
	// CollectUserContactCountryUpdates reads whatever it needs for spaceID and
	// returns the pending record updates. Implementations must not perform any
	// writes (tx.Insert/tx.Update/tx.Set/tx.Delete) from this method.
	CollectUserContactCountryUpdates(
		ctx facade.ContextWithUser,
		tx dal.ReadwriteTransaction,
		spaceID coretypes.SpaceID,
		userID string,
		countryID string,
	) ([]ContactusCountryPendingUpdate, error)

	// ApplyUserContactCountryUpdates writes the updates previously collected by
	// CollectUserContactCountryUpdates across one or more spaces. Implementations
	// must not perform any reads (tx.Get/tx.GetMulti) from this method.
	ApplyUserContactCountryUpdates(
		ctx facade.ContextWithUser,
		tx dal.ReadwriteTransaction,
		updates []ContactusCountryPendingUpdate,
	) error
}

var contactusCountryUpdater ContactusCountryUpdater

// RegisterContactusCountryUpdater registers the contactus implementation used by SetUserCountry.
// Called once at startup from contactus.Extension().
func RegisterContactusCountryUpdater(u ContactusCountryUpdater) {
	contactusCountryUpdater = u
}
