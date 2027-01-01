package facade4invitus_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// kindsBeforeTheRules are older than CodeRules and have their own validation. A
// new kind without a PIN goes into dbo4invitus.MayLackPIN and is reached through
// ProductKinds.
var kindsBeforeTheRules = []dbo4invitus.CodeKind{
	{Product: dbo4invitus.QnAStageProductID, TargetType: dbo4invitus.TargetTypeQnAStageVoucher},
	{Product: dbo4invitus.QnAStageProductID, TargetType: dbo4invitus.TargetTypeQnAStageDiscountCode},
	{Product: dbo4invitus.QnAStageProductID, TargetType: dbo4invitus.TargetTypeQnAStageFreeShows},
}

// kindsWithTheirOwnPackage are a room code, whose product counts the wrong ones
// (roomcode4invitus), and a referral code, which is public and whose routes never
// say whether it exists (referral4invitus).
var kindsWithTheirOwnPackage = []string{dbo4invitus.TargetTypeHextlersRoom, dbo4invitus.TargetTypeReferral}

// kindsThatNeedAPIN returns the kinds whose rule says "none" and that are not
// known here. TestProductKinds and TestEveryDoorHidesCodesWithoutPIN cover every
// kind that MayLackPIN.
func kindsThatNeedAPIN(rules map[dbo4invitus.CodeKind]dbo4invitus.CodeRule) (kinds []dbo4invitus.CodeKind) {
	for kind, rule := range rules {
		if rule.PIN != dbo4invitus.PINRequired && !dbo4invitus.MayLackPIN(kind.TargetType) &&
			!slices.Contains(kindsWithTheirOwnPackage, kind.TargetType) && !slices.Contains(kindsBeforeTheRules, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func TestCodeRulesAllowNoPINOnlyForKnownKinds(t *testing.T) {
	if kinds := kindsThatNeedAPIN(dbo4invitus.CodeRules()); len(kinds) != 0 {
		t.Errorf("these kinds need a PIN: %v", kinds)
	}
	for _, kind := range []dbo4invitus.CodeKind{
		{Product: "committedme", TargetType: "tracker"},
		{Product: "", TargetType: ""},
		{Product: "hextlers", TargetType: dbo4invitus.TargetTypeQnAStageVoucher},
	} {
		wrong := dbo4invitus.CodeRules()
		wrong[kind] = dbo4invitus.CodeRule{PIN: dbo4invitus.PINNone, Length: dbo4invitus.AccessCodeLength}
		if kinds := kindsThatNeedAPIN(wrong); !slices.Equal(kinds, []dbo4invitus.CodeKind{kind}) {
			t.Errorf("%v got no PIN and nobody noticed: %v", kind, kinds)
		}
	}
	if len(kindsBeforeTheRules) != 3 || len(kindsWithTheirOwnPackage) != 2 {
		t.Error("no new kind may join these lists")
	}
}

// productInvites has one invite without a PIN of every kind that MayLackPIN.
func productInvites(t *testing.T) map[string]*dbo4invitus.InviteDbo {
	t.Helper()
	invites := map[string]*dbo4invitus.InviteDbo{}
	for targetType, targets := range map[string][]string{
		dbo4invitus.TargetTypeCMReferral:    {"host"},
		dbo4invitus.TargetTypeCMGroup:       {"group", "host"},
		dbo4invitus.TargetTypeCMVoucher:     {"voucher", "0"},
		dbo4invitus.TargetTypeCommitment:    {"goal", "referee", "accept"},
		dbo4invitus.TargetTypeQnAStageGuest: {"space", "show", "host"},
	} {
		invite := roomInvite()
		invite.TargetType, invite.TargetIDs, invite.Product, invite.Limit = targetType, targets, "", 1
		if err := invite.Validate(); err != nil {
			t.Fatal(targetType, err)
		}
		invites[targetType] = invite
	}
	for kind := range dbo4invitus.CodeRules() {
		if dbo4invitus.MayLackPIN(kind.TargetType) && invites[kind.TargetType] == nil {
			t.Errorf("%s has no test invite", kind.TargetType)
		}
	}
	return invites
}

func TestEveryDoorHidesCodesWithoutPIN(t *testing.T) {
	invites := productInvites(t)
	for targetType, invite := range invites {
		var others facade4invitus.ProductKinds
		for other := range invites {
			if other != targetType {
				others = append(others, other)
			}
		}
		t.Run(targetType, func(t *testing.T) {
			everyDoorHides(t, hiddenCode{code: "K7M4PXQ2R", absent: "222222222", invite: invite, others: others})
		})
	}
}

// The product itself reaches its invites, with and without a PIN, under the
// limit on wrong tries.
func TestProductKinds(t *testing.T) {
	const withoutPIN, withPIN = "K7M4PXQ2R", "K7M4PXQ"
	for targetType, invite := range productInvites(t) {
		t.Run(targetType, func(t *testing.T) {
			facade4invitus.FreshTries(t)
			db, kinds := doorDB(t), facade4invitus.ProductKinds{targetType}
			sealed := *invite
			sealed.Pin = "abcdefghjk"
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), stranger)
			if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.InsertMulti(ctx, []record.Record{
					facade4invitus.NewMassInviteEntryWithDbo(withoutPIN, invite).Record,
					facade4invitus.NewMassInviteEntryWithDbo(withPIN, &sealed).Record,
				})
			}); err != nil {
				t.Fatal(err)
			}

			for _, tc := range []struct {
				code, pin string
				wrongPIN  bool
			}{{withoutPIN, "", false}, {withoutPIN, "abcdefghjk", true}, {withPIN, "abcdefghjk", false}, {withPIN, "", true}, {withPIN, "x", true}} {
				got, err := kinds.Open(ctx, db, tc.code, tc.pin)
				if wrong := errors.Is(err, facade4invitus.ErrInvitePinDoesNotMatch); wrong != tc.wrongPIN || !wrong && (err != nil || got.ID != tc.code) || wrong && got.Data != nil {
					t.Errorf("%+v: %+v, %v", tc, got, err)
				}
			}
			if got, err := kinds.Get(ctx, db, withPIN); err != nil || got.Data.Pin != sealed.Pin {
				t.Errorf("Get: %+v, %v", got, err)
			}
			if got, err := kinds.List(ctx, targetType, invite.TargetIDs[0], 10); err != nil || len(got) != 2 {
				t.Errorf("List: %v, %v", got, err)
			}
			if got, err := kinds.SetStatus(ctx, withoutPIN, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent); err != nil || got.Data.Status != dbo4invitus.InviteStatusSent {
				t.Errorf("SetStatus: %+v, %v", got, err)
			}
			claim := func(code, pin string) error {
				_, err := kinds.Claim(ctx, facade4invitus.ClaimInviteRequest{
					InviteRequest: facade4invitus.InviteRequest{InviteID: code, Pin: pin}, Operation: facade4invitus.InviteClaimOperationAccept})
				return err
			}
			if err := claim(withPIN, ""); !errors.Is(err, facade4invitus.ErrInvitePinDoesNotMatch) {
				t.Errorf("Claim without the PIN: %v", err)
			}
			if err := claim(withoutPIN, ""); err != nil {
				t.Errorf("Claim: %v", err)
			}
			if got := storedCode(t, db, withoutPIN); !slices.Equal(got.AcceptedByUserIDs, []string{stranger}) {
				t.Errorf("claimed by %v", got.AcceptedByUserIDs)
			}

			// One person's wrong tries do not stop another person.
			facade4invitus.FreshTries(t)
			for i := range tries4invitus.WrongPerCaller {
				if _, err := kinds.Open(ctx, db, fmt.Sprint("22222", 22+i), ""); !record.IsNotFound(err) {
					t.Fatalf("try %d: %v", i, err)
				}
			}
			var limited *tries4invitus.LimitedError
			if _, err := kinds.Open(ctx, db, withoutPIN, ""); !errors.As(err, &limited) {
				t.Errorf("no limit: %v", err)
			}
			if err := claim(withoutPIN, ""); !errors.As(err, &limited) {
				t.Errorf("Claim has no limit: %v", err)
			}
			if _, err := kinds.Open(facade.NewContextWithUserID(ctx, "somebody"), db, withoutPIN, ""); err != nil {
				t.Errorf("another person: %v", err)
			}
		})
	}
}

type brokenDB struct{ dal.DB }

func (brokenDB) Get(_ context.Context, r record.Record) error {
	return fmt.Errorf("can not read %v", r.Key())
}

func TestProductKindsErrors(t *testing.T) {
	facade4invitus.FreshTries(t)
	kinds := facade4invitus.ProductKinds{dbo4invitus.TargetTypeCMGroup}
	db := brokenDB{doorDB(t)}
	for range tries4invitus.WrongPerCaller + 1 {
		if _, err := kinds.Open(context.Background(), db, "K7M4PXQ", ""); err == nil || record.IsNotFound(err) || strings.Contains(err.Error(), "K7M4PXQ") {
			t.Fatalf("got %v", err)
		}
	}
	noDB := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("no database")
	}), stranger)
	_, claimErr := kinds.Claim(noDB, facade4invitus.ClaimInviteRequest{})
	_, statusErr := kinds.SetStatus(noDB, "K7M4PXQ", "", dbo4invitus.InviteStatusSent)
	_, listErr := kinds.List(noDB, dbo4invitus.TargetTypeCMGroup, "group", 1)
	if claimErr == nil || statusErr == nil || listErr == nil {
		t.Errorf("%v, %v, %v", claimErr, statusErr, listErr)
	}
}

// A new invite follows the rule of its kind. One that was stored before stays
// as it is when the rule changes.
func TestNewInvitesFollowTheRule(t *testing.T) {
	db := doorDB(t)
	invite := productInvites(t)[dbo4invitus.TargetTypeCMGroup]
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "host")
	code := "mi_" + strings.Repeat("a", 32)
	make := func(code string) error {
		_, err := facade4invitus.CreateMassInviteWithID(ctx, code, facade4invitus.CreateMassInviteRequest{Invite: *invite},
			func() dbmodels.RemoteClientInfo { return invite.Created.Client })
		return err
	}
	facade4invitus.SetNeedsPIN(t, false)
	if err := make(code); err != nil {
		t.Fatal(err)
	}
	facade4invitus.SetNeedsPIN(t, true)
	if err := make("mi_" + strings.Repeat("b", 32)); err == nil || !strings.Contains(err.Error(), "pin") {
		t.Errorf("made without a PIN: %v", err)
	}
	if _, err := (facade4invitus.ProductKinds{dbo4invitus.TargetTypeCMGroup}).Open(ctx, db, code, ""); err != nil {
		t.Errorf("the link that was sent is broken: %v", err)
	}
}
