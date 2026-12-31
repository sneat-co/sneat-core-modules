package facade4invitus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatmemdb"
)

// A code is short. Whoever could ask another door whether it exists would
// guess past the limit of the product, so all of them say the same as for a
// code that does not exist.
func TestGenericDoorsDoNotConfirmARoomCode(t *testing.T) {
	const code, missing = "K7M4PX", "222222"
	db := sneatmemdb.New()
	hiddenInvite := dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link",
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "host"}}},
		FromUserID: "host", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeHextlersRoom,
		TargetIDs: []string{"game"}, Product: dbo4invitus.HextlersProductID, Limit: 3,
		CreatedAt: time.Now(), Expires: time.Now().Add(time.Hour),
		Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "hextlers", RemoteAddr: "room-server"}},
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, NewMassInviteEntryWithDbo(code, &hiddenInvite).Record)
	}); err != nil {
		t.Fatal(err)
	}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "stranger")
	generic := NewService(db)
	doors := map[string]func(id string) error{
		"join info": func(id string) error {
			_, err := generic.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: id, Pin: "1234"})
			return err
		},
		"get invite": func(id string) error {
			invite, r, err := GetInviteByID(ctx, db, id)
			if invite.TargetType != "" || r.Data().(*dbo4invitus.InviteDbo).TargetType != "" {
				t.Error("a refused read returned the invite")
			}
			return err
		},
		"get personal invite": func(id string) error {
			invite, err := GetPersonalInviteByID(ctx, db, id)
			if invite.Data.TargetType != "" {
				t.Error("a refused read returned the invite")
			}
			return err
		},
		"claim": func(id string) error {
			invite, err := generic.ClaimInvite(ctx, ClaimInviteRequest{
				InviteRequest: InviteRequest{InviteID: id, Pin: "1234"}, Operation: InviteClaimOperationAccept})
			if invite.Data != nil && invite.Data.TargetType != "" {
				t.Error("a refused claim returned the invite")
			}
			return err
		},
		"status": func(id string) error {
			invite, err := generic.SetInviteStatus(ctx, id, "", dbo4invitus.InviteStatusRevoked)
			if invite.Data != nil && invite.Data.TargetType != "" {
				t.Error("a refused change returned the invite")
			}
			return err
		},
	}
	doors["personal invite in a space"] = func(id string) error {
		invite, _, err := getPersonalInviteRecords(ctx, db, &customSpaceContactsSession{sessionWithExistingSpace: sessionWithExistingSpace{exists: true}}, id)
		if invite.Data != nil && invite.Data.TargetType != "" {
			t.Error("a refused read returned the invite")
		}
		return err
	}
	for name, ask := range doors {
		hidden, absent := ask(code), ask(missing)
		if hidden == nil || absent == nil {
			t.Fatalf("%s: %v and %v", name, hidden, absent)
		}
		if got := strings.ReplaceAll(hidden.Error(), code, missing); got != absent.Error() {
			t.Errorf("%s tells a room code from nothing:\n%s\n%s", name, got, absent)
		}
	}
	left := NewMassInviteEntry(code)
	if err := db.Get(ctx, left.Record); err != nil || left.Data.Status != dbo4invitus.InviteStatusPending || left.Data.AcceptedCount != 0 {
		t.Fatal("a generic door changed a room code")
	}
}
