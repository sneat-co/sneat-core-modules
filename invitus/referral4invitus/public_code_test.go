package referral4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

const publicCode = "K7M4PXQ"

// A short code and the long ID of one referrer both count, from the link to
// the first purchase.
func TestPublicCodeIsAReferralCode(t *testing.T) {
	ctx := context.Background()
	reader := readerWith("ann")
	reader.invites[publicCode] = referral("qnastage", "bob")
	store := &fakeStore{}
	capture, err := NewAccountCodes(config(store), func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	codes := ReferralCodes{codeOf("ann", t0), {Code: publicCode, At: t0.Add(time.Minute)}}
	now := t0.Add(time.Hour)
	write, err := capture(ctx, reader, "qnastage", "buyer", codes, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = write(ctx, nil); err != nil || len(store.rec.Candidates) != 2 {
		t.Fatalf("%+v, %v", store.rec, err)
	}
	store.reverse = map[string]Record{"ann": {}, "bob": {}}
	fix, err := NewAccountFixPoint(config(store), func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if write, err = fix(ctx, reader, "qnastage", "buyer", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = write(ctx, nil); err != nil || store.rec.Fixed == nil || store.rec.Fixed.ReferrerID != "bob" {
		t.Fatalf("%+v, %v", store.rec, err)
	}
	got, _, err := config(store).FixedCodeRecording(ctx, reader, "qnastage", "buyer")
	if err != nil || got.Code != publicCode || got.ReferrerID != "bob" {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestPublicCodeOfAnotherKindIsNoReferral(t *testing.T) {
	reader := readerWith()
	for name, mutate := range map[string]func(*dbo4invitus.InviteDbo){
		"missing":         nil,
		"another kind":    func(v *dbo4invitus.InviteDbo) { v.TargetType = dbo4invitus.TargetTypeCMReferral },
		"another product": func(v *dbo4invitus.InviteDbo) { v.TargetIDs[0] = "committedme" },
		"revoked":         func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked },
		"own":             func(v *dbo4invitus.InviteDbo) { v.FromUserID, v.TargetIDs[1] = "buyer", "buyer" },
	} {
		delete(reader.invites, publicCode)
		if mutate != nil {
			invite := referral("qnastage", "bob")
			mutate(&invite)
			reader.invites[publicCode] = invite
		}
		got, err := resolveCodes(context.Background(), reader, testKey, "qnastage", "buyer", ReferralCodes{{Code: publicCode, At: t0}}, t0)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}
