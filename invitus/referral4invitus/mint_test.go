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
	a, err := mint(uctx, "qnastage", testClient)
	if err != nil {
		t.Fatal(err)
	}
	b, err := mint(uctx, "qnastage", testClient)
	if err != nil || a != b || a != InviteID(testKey, "qnastage", "rR") {
		t.Fatalf("minting again must replay the same code: %s %s %v", a, b, err)
	}
	invite := facade4invitus.NewMassInviteEntry(a)
	if err = db.Get(ctx, invite.Record); err != nil {
		t.Fatal(err)
	}
	if d := invite.Data; d.Pin != "" || d.TargetType != dbo4invitus.TargetTypeReferral || d.TargetIDs[0] != "qnastage" || d.TargetIDs[1] != "rR" {
		t.Fatalf("stored invite %+v", d)
	}
}

func shortMint(t *testing.T) Mint {
	t.Helper()
	mint, err := NewMint(Config{IDKey: testKey, Products: []string{dbo4invitus.OneDollarSpotProductID}})
	if err != nil {
		t.Fatal(err)
	}
	linkLength(t, dbo4invitus.PublicCodeLength)
	return mint
}

// linkLength is the length of new links in a test.
func linkLength(t *testing.T, length int) {
	t.Helper()
	rule := codeRuleOf
	t.Cleanup(func() { codeRuleOf = rule })
	other := dbo4invitus.PublicCodeLength + dbo4invitus.LongInviteIDLength - length
	codeRuleOf = func(string, string) dbo4invitus.CodeRule {
		return dbo4invitus.CodeRule{PIN: dbo4invitus.PINNone, Length: length, Other: other}
	}
}

func putInvite(t *testing.T, ctx context.Context, db dal.DB, id string, invite dbo4invitus.InviteDbo) {
	t.Helper()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, facade4invitus.NewMassInviteEntryWithDbo(id, &invite).Record)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMint_ShortCode(t *testing.T) {
	ctx, db := protectedDB(t)
	mint, uctx := shortMint(t), facade.NewContextWithUserID(ctx, "rR")
	code, err := mint(uctx, "onedollarspot", testClient)
	if err != nil || !dbo4invitus.IsPublicCode(code) {
		t.Fatal(code, err)
	}
	if again, err := mint(uctx, "onedollarspot", testClient); err != nil || again != code {
		t.Fatal("minting again must replay the same code", again, err)
	}
	invite := facade4invitus.NewMassInviteEntry(code)
	if err = db.Get(ctx, invite.Record); err != nil {
		t.Fatal(err)
	}
	if got, ok := validReferral(*invite.Data, testKey, code, "onedollarspot", "friend", t0); !ok || got != "rR" {
		t.Fatal("the code must attribute the referrer", got, ok)
	}
	invite.Data.Status = dbo4invitus.InviteStatusRevoked
	putInvite(t, ctx, db, code, *invite.Data)
	if _, err = mint(uctx, "onedollarspot", testClient); !errors.Is(err, ErrReferralLinkVoided) {
		t.Fatal("a revoked link", err)
	}
}

func TestMint_ShortCodeTakenByAnother(t *testing.T) {
	ctx, db := protectedDB(t)
	mint := shortMint(t)
	first, err := mint(facade.NewContextWithUserID(ctx, "rR"), "onedollarspot", testClient)
	if err != nil {
		t.Fatal(err)
	}
	invite := facade4invitus.NewMassInviteEntry(first)
	if err = db.Get(ctx, invite.Record); err != nil {
		t.Fatal(err)
	}
	other := *invite.Data
	other.TargetIDs, other.FromUserID, other.From.UserID = []string{"onedollarspot", "other"}, "other", "other"
	putInvite(t, ctx, db, first, other)

	second, err := mint(facade.NewContextWithUserID(ctx, "rR"), "onedollarspot", testClient)
	if err != nil || second == first || !dbo4invitus.IsPublicCode(second) {
		t.Fatal("want the next code", first, second, err)
	}
	if err = db.Get(ctx, invite.Record); err != nil || invite.Data.FromUserID != "other" || invite.Data.Status != dbo4invitus.InviteStatusPending {
		t.Fatal("the invite of the other person changed", invite.Data, err)
	}
}

// A person has one link, whatever the rule says now. Ending it ends them all.
func TestMint_OneLinkInBothForms(t *testing.T) {
	for _, lengths := range [][2]int{{dbo4invitus.LongInviteIDLength, dbo4invitus.PublicCodeLength}, {dbo4invitus.PublicCodeLength, dbo4invitus.LongInviteIDLength}} {
		ctx, db := protectedDB(t)
		mint, uctx := shortMint(t), facade.NewContextWithUserID(ctx, "rR")
		linkLength(t, lengths[0])
		code, err := mint(uctx, "onedollarspot", testClient)
		if err != nil || len(code) != lengths[0] {
			t.Fatal(code, err)
		}
		linkLength(t, lengths[1])
		if again, err := mint(uctx, "onedollarspot", testClient); err != nil || again != code {
			t.Fatal(again, err)
		}
		invite := facade4invitus.NewMassInviteEntry(code)
		if err = db.Get(ctx, invite.Record); err != nil {
			t.Fatal(err)
		}
		if _, ok := validReferral(*invite.Data, testKey, code, "onedollarspot", "friend", t0); !ok {
			t.Fatal("the link must go on working")
		}
		invite.Data.Status = dbo4invitus.InviteStatusRevoked
		putInvite(t, ctx, db, code, *invite.Data)
		for _, length := range lengths {
			linkLength(t, length)
			if _, err = mint(uctx, "onedollarspot", testClient); !errors.Is(err, ErrReferralLinkVoided) {
				t.Fatal("a revoked link must not come back", err)
			}
		}
	}
}

func TestMint_Refusals(t *testing.T) {
	ctx, db := protectedDB(t)
	mint, _ := NewMint(config(nil))
	uctx := facade.NewContextWithUserID(ctx, "rR")
	if _, err := mint(uctx, "committedme", testClient); !errors.Is(err, facade.ErrBadRequest) {
		t.Errorf("unknown product: %v", err)
	}
	if _, err := mint(uctx, "qnastage", func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} }); err == nil {
		t.Error("an invite Invitus refuses (no client info) must be an error")
	}
	code, _ := mint(uctx, "qnastage", testClient)
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, facade4invitus.NewInviteKey(code), []update.Update{update.ByFieldName("status", dbo4invitus.InviteStatusRevoked)})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mint(uctx, "qnastage", testClient); !errors.Is(err, ErrReferralLinkVoided) {
		t.Errorf("a revoked link: %v", err)
	}
	if _, err := NewMint(Config{}); err == nil {
		t.Error("an invalid config must be refused")
	}
}
