package facade4spaceus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/with"
)

// Issue #394: the user validation error after adding the Space brief names fields, never values.
func TestCreateSpaceInvalidUserErrorHasNoUserValues(t *testing.T) {
	const phone = "+10000000007"
	withLifecycleContributor(t)
	db := sneatcoretesting.NewMemoryDB()
	user := newLifecycleCreationUser(t)
	insertRenameFixtures(t, db, user.Record)
	user.Data.Phones = map[string]*with.CommunicationChannelProps{phone: {Type: "personal"}} // no created fields

	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params := &CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
		return CreateSpaceTxWorker(ctx, tx, time.Now(), dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Group"}, params)
	})
	if err == nil {
		t.Fatal("expected the user validation error")
	}
	text := err.Error()
	if strings.Contains(text, phone) || !strings.Contains(text, "user record is not valid after adding new space info") ||
		!strings.Contains(text, "fields=[phones") || !strings.Contains(text, "userID="+user.ID) {
		t.Errorf("error = %s, want the user ID and the phones field without the number", text)
	}
}
