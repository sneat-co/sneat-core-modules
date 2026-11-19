package referral4invitus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func TestMint_StablePinlessReferralInvite(t *testing.T) {
	ctx, db := protectedDB(t)
	mint, err := NewMint(config(nil))
	if err != nil {
		t.Fatal(err)
	}
	uctx := facade.NewContextWithUserID(ctx, "rR")
	a, err := mint(uctx, "askstage", testClient)
	if err != nil {
		t.Fatal(err)
	}
	b, err := mint(uctx, "askstage", testClient)
	if err != nil || a != b || a != InviteID(testKey, "askstage", "rR") {
		t.Fatalf("minting again must replay the same code: %s %s %v", a, b, err)
	}
	invite := facade4invitus.NewMassInviteEntry(a)
	if err = db.Get(ctx, invite.Record); err != nil {
		t.Fatal(err)
	}
	if d := invite.Data; d.Pin != "" || d.TargetType != dbo4invitus.TargetTypeReferral || d.TargetIDs[0] != "askstage" || d.TargetIDs[1] != "rR" {
		t.Fatalf("stored invite %+v", d)
	}
}

func TestMint_Refusals(t *testing.T) {
	ctx, db := protectedDB(t)
	mint, _ := NewMint(config(nil))
	uctx := facade.NewContextWithUserID(ctx, "rR")
	if _, err := mint(uctx, "committedme", testClient); !errors.Is(err, facade.ErrBadRequest) {
		t.Errorf("unknown product: %v", err)
	}
	if _, err := mint(uctx, "askstage", func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} }); err == nil {
		t.Error("an invite Invitus refuses (no client info) must be an error")
	}
	code, _ := mint(uctx, "askstage", testClient)
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, facade4invitus.NewInviteKey(code), []update.Update{update.ByFieldName("status", dbo4invitus.InviteStatusRevoked)})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mint(uctx, "askstage", testClient); !errors.Is(err, ErrReferralLinkVoided) {
		t.Errorf("a revoked link: %v", err)
	}
	if _, err := NewMint(Config{}); err == nil {
		t.Error("an invalid config must be refused")
	}
}
