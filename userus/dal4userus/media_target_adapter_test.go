package dal4userus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/media/models4media"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestMediaTargetAdapterRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntry("u1")
	user.Data.ContactBase = briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{Type: briefs4contactus.ContactTypePerson, Gender: "unknown", AgeGroup: "unknown", Names: &person.NameFields{FirstName: "Test"}},
		Status:       briefs4contactus.ContactStatusActive,
	}
	user.Data.CountryID = with.UnknownCountryID
	user.Data.CreatedAt = time.Now()
	user.Data.CreatedBy = "u1"
	user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	target := models4media.Target{Scope: models4media.TargetScopeRoot, Type: "user", ID: "u1"}
	want := &models4media.Ref{MediaID: "m_abcdefghijklmnopqrstuvwxyz"}
	adapter := MediaTargetAdapter{}
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		current, err := adapter.Current(ctx, tx, target, "avatar")
		if err != nil {
			return err
		}
		if current != nil {
			t.Fatalf("initial media ref = %+v, want nil", current)
		}
		return adapter.Set(ctx, tx, target, "avatar", want)
	}); err != nil {
		t.Fatal(err)
	}
	stored := dbo4userus.NewUserEntry("u1")
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatal(err)
	}
	if !stored.Data.AvatarMedia.Equal(want) {
		t.Fatalf("stored media ref = %+v, want %+v", stored.Data.AvatarMedia, want)
	}
}
