package referral4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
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

// Each different code that a person sends is one try of their account.
func TestPresentedCodesAreTries(t *testing.T) {
	previous := codeTries
	t.Cleanup(func() { codeTries = previous })
	codeTries = tries4invitus.New(nil)
	ctx, now := context.Background(), t0.Add(time.Hour)
	yes := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	reader := readerWith("ann")
	reader.invites[publicCode] = referral("qnastage", "bob")
	reader.invites["2222229"] = dbo4invitus.InviteDbo{TargetType: dbo4invitus.TargetTypeCMGroup}
	store := &fakeStore{}
	capture, err := NewAccountCodes(config(store), yes)
	if err != nil {
		t.Fatal(err)
	}
	var wrong ReferralCodes
	for i := range 10 {
		wrong = append(wrong, ReferralCode{Code: fmt.Sprint("222222", string(dbo4invitus.RoomCodeLetters[i])), At: t0})
	}
	for range 2 { // the browser sends the same codes again
		if _, err = capture(ctx, reader, "qnastage", "buyer", wrong, now); err != nil {
			t.Fatal(err)
		}
	}
	more := ReferralCodes{{Code: publicCode, At: t0}, codeOf("ann", t0)}
	var limited *tries4invitus.LimitedError
	if write, err := capture(ctx, reader, "qnastage", "buyer", more, now); write != nil || !errors.As(err, &limited) {
		t.Fatalf("no limit: %v", err)
	}
	if write, err := capture(ctx, reader, "qnastage", "another", more, now); err != nil || write == nil {
		t.Fatalf("another account: %v", err)
	}
	// A voucher, a discount code and a long link are read as before.
	reader.invites[testCodeID] = discountInvite(dbo4invitus.TargetTypeQnAStageDiscountCode, "cara", "youtube")
	if write, err := capture(ctx, reader, "qnastage", "buyer", ReferralCodes{{Code: testCodeID, At: t0}, codeOf("ann", t0)}, now); err != nil || write == nil {
		t.Fatalf("a discount code: %v", err)
	}

	// The first show finds every referrer, whatever the limit says.
	fix, err := NewAccountFixPoint(config(store), yes)
	if err != nil {
		t.Fatal(err)
	}
	store.reverse = map[string]Record{"ann": {}, "bob": {}}
	write, err := fix(ctx, reader, "qnastage", "buyer", ReferralCodes{codeOf("ann", t0), {Code: publicCode, At: t0.Add(time.Minute)}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = write(ctx, nil); err != nil || store.rec.Fixed == nil || store.rec.Fixed.ReferrerID != "bob" {
		t.Fatalf("%+v, %v", store.rec, err)
	}

	_, err = resolveCodes(ctx, failingReader{}, testKey, "qnastage", "buyer", ReferralCodes{{Code: publicCode, At: t0}}, now)
	if err == nil || strings.Contains(err.Error(), publicCode) {
		t.Errorf("the answer repeats the code: %v", err)
	}
}

type failingReader struct{ dal.ReadSession }

func (failingReader) Get(_ context.Context, r record.Record) error {
	return fmt.Errorf("can not read %v", r.Key())
}
