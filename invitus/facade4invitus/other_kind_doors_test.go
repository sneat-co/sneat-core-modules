package facade4invitus_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

const freeCode = "222222222"

// otherKinds are invites that the generic routes do not lead to. All have a
// code that is as long as freeCode, so the answers can be compared.
func otherKinds(now time.Time) map[string]*dbo4invitus.InviteDbo {
	mass := func(targetType, pin string, targets ...string) *dbo4invitus.InviteDbo {
		return &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link",
				From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "host"}}},
			FromUserID: "host", Status: dbo4invitus.InviteStatusPending, Pin: pin, TargetType: targetType, TargetIDs: targets, CreatedAt: now,
			Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
		}
	}
	elsewhere := mass("", "1234")
	elsewhere.Type, elsewhere.SpaceID, elsewhere.ToSpaceContactID = dbo4invitus.InviteTypePersonal, "otherspace", "otherspace:guest"
	elsewhere.Roles, elsewhere.ComposeOnly = []string{"contributor"}, true
	elsewhere.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "guest", Channel: "link", Title: "Guest"}}
	guest, freeShows, voucher := mass(dbo4invitus.TargetTypeQnAStageGuest, "1234", "space", "show", "host"),
		mass(dbo4invitus.TargetTypeQnAStageFreeShows, "", "host", "email:ann@example.com"),
		mass(dbo4invitus.TargetTypeQnAStageVoucher, "", "host", "2027-01")
	guest.Limit, freeShows.Limit, voucher.Limit = 1, 1, 1
	freeShows.GrantUnits, freeShows.GrantBand = 2, "1"
	freeShows.Expires, voucher.Expires = now.Add(time.Hour), now.Add(time.Hour)
	return map[string]*dbo4invitus.InviteDbo{
		"K7M4PXQ22": mass(dbo4invitus.TargetTypeReferral, "", "onedollarspot", "host"),
		"K7M4PXQ23": voucher,
		"K7M4PXQ24": mass(dbo4invitus.TargetTypeQnAStageDiscountCode, "", "host", "youtube"),
		"K7M4PXQ25": freeShows,
		"K7M4PXQ26": guest,
		"K7M4PXQ27": mass("commitment", "1234", "commitment", "assignment", "accept"),
		"K7M4PXQ28": mass(dbo4invitus.TargetTypeCMVoucher, "1234", "voucher", "0"),
		"K7M4PXQ29": mass("", "1234"),
		"K7M4PXQ2B": elsewhere,
	}
}

// Every generic route gives one answer for a code that does not exist and for a
// code of another kind, also with its right PIN.
func TestGenericRoutesAnswerTheSameForAnotherKind(t *testing.T) {
	db, kinds := doorDB(t), otherKinds(time.Now().UTC())
	facade4invitusAccess(t, doorContacts{db: db})
	var records []record.Record
	for code, invite := range kinds {
		records = append(records, facade4invitus.NewMassInviteEntryWithDbo(code, invite).Record)
	}
	ctx := facade.WithSneatDB(context.Background(), db)
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, records)
	}); err != nil {
		t.Fatal(err)
	}
	routes := inviteRoutes(t, db)
	for request, body := range map[string]string{
		"GET /v0/invites/personal_invite?spaceID=doorspace&inviteID={code}": `   {}`,
		"POST /v0/invites/accept_personal_invite":                           `{"spaceID":"doorspace","inviteID":"{code}","pin":"1234","operation":"accept"}`,
		"POST /v0/invites/decline_personal_invite":                          `{"spaceID":"doorspace","inviteID":"{code}","pin":"1234","operation":"decline"}`,
		"POST /v0/space/join_info":                                          `{"inviteID":"{code}","pin":"1234"}`,
		"POST /v0/invites/revoke_space_invites":                             `{"spaceID":"doorspace","inviteID":"{code}"}`,
	} {
		method, target, _ := strings.Cut(request, " ")
		path, _, _ := strings.Cut(target, "?")
		ask := func(code string) string {
			facade4invitus.FreshTries(t)
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, strings.ReplaceAll(target, "{code}", code), strings.NewReader(strings.ReplaceAll(body, "{code}", code)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "http://localhost:3000")
			routes[method+" "+path](w, r.WithContext(facade.WithSneatDB(r.Context(), db)))
			if strings.Contains(w.Body.String(), code) {
				t.Errorf("%s: the answer repeats the code: %s", request, w.Body)
			}
			return fmt.Sprint(w.Code, " ", w.Body)
		}
		missing := ask(freeCode)
		if !strings.HasPrefix(missing, "400 ") {
			t.Errorf("%s was not really asked: %s", request, missing)
		}
		for code, invite := range kinds {
			if path == "/v0/space/join_info" && invite.To != nil {
				continue // It asks for the code and the PIN only, and both are right.
			}
			if got := ask(code); got != missing {
				t.Errorf("%s, %s %q:\n%s\n%s", request, invite.Type, invite.TargetType, got, missing)
			}
		}
	}

	// The generic claim does not know the kinds that only their product claims.
	user := facade.NewContextWithUserID(ctx, stranger)
	claim := func(code string) seen {
		facade4invitus.FreshTries(t)
		got := lookEntry(facade4invitus.ClaimInvite(user, facade4invitus.ClaimInviteRequest{
			InviteRequest: facade4invitus.InviteRequest{InviteID: code}, Operation: facade4invitus.InviteClaimOperationAccept}))
		got.text, got.recordError = strings.ReplaceAll(got.text, code, freeCode), strings.ReplaceAll(got.recordError, code, freeCode)
		return got
	}
	missing := claim(freeCode)
	for code, invite := range kinds {
		if got := claim(code); dbo4invitus.IsProductClaimedTargetType(invite.TargetType) && !reflect.DeepEqual(got, missing) {
			t.Errorf("%s:\n%+v\n%+v", invite.TargetType, got, missing)
		}
	}
}

// Everything that looks up an invite for a person stops after ten wrong tries,
// and a right one does not count.
func TestLookupsLimitWrongTries(t *testing.T) {
	db := doorDB(t)
	facade4invitusAccess(t, doorContacts{db: db})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), stranger)
	inSpace := dto4spaceus.SpaceRequest{SpaceID: doorSpaceID}
	claim := func(code string) facade4invitus.ClaimInviteRequest {
		return facade4invitus.ClaimInviteRequest{InviteRequest: facade4invitus.InviteRequest{InviteID: code, Pin: "1234"},
			Operation: facade4invitus.InviteClaimOperationAccept}
	}
	lookups := map[string]func(code string) error{
		"GetPersonal": func(code string) error {
			_, err := facade4invitus.GetPersonal(ctx, facade4invitus.GetPersonalInviteRequest{SpaceRequest: inSpace, InviteID: code})
			return err
		},
		"ClaimPersonalInvite": func(code string) error {
			_, err := facade4invitus.ClaimPersonalInvite(ctx, facade4invitus.ClaimPersonalInviteRequest{SpaceRequest: inSpace, ClaimInviteRequest: claim(code)})
			return err
		},
		"ClaimInvite": func(code string) error { _, err := facade4invitus.ClaimInvite(ctx, claim(code)); return err },
		"RevokeSpaceInvites": func(code string) error {
			_, err := facade4invitus.RevokeSpaceInvites(ctx, facade4invitus.RevokeSpaceInvitesRequest{SpaceRequest: inSpace, InviteID: code})
			return err
		},
		"GetSpaceJoinInfo": func(code string) error {
			_, err := facade4invitus.GetSpaceJoinInfo(ctx, facade4invitus.JoinInfoRequest{InviteID: code, Pin: "1234"})
			return err
		},
	}
	for name, lookup := range lookups {
		facade4invitus.FreshTries(t)
		for i := range 10 {
			if err := lookup(fmt.Sprint("2222222", 20+i)); err == nil || strings.Contains(err.Error(), "too many") {
				t.Fatalf("%s, try %d: %v", name, i, err)
			}
		}
		if err := lookup("222222255"); err == nil || !strings.Contains(err.Error(), "too many wrong invite links") {
			t.Errorf("%s has no limit: %v", name, err)
		}
		if err := lookup("mi_" + strings.Repeat("a", 32)); err == nil || strings.Contains(err.Error(), "too many") {
			t.Errorf("%s: a long ID has no limit: %v", name, err)
		}
	}

	// The routes answer 429.
	routes := inviteRoutes(t, db)
	bodies := map[string]string{
		"GET /v0/invites/personal_invite":         "",
		"POST /v0/invites/accept_personal_invite": `{"spaceID":"doorspace","inviteID":"222222255","pin":"1234","operation":"accept"}`,
		"POST /v0/space/join_info":                `{"inviteID":"222222255","pin":"1234"}`,
		"POST /v0/invites/revoke_space_invites":   `{"spaceID":"doorspace","inviteID":"222222255"}`,
	}
	facade4invitus.FreshTries(t)
	for i := range 10 {
		_ = lookups["ClaimInvite"](fmt.Sprint("2222222", 20+i))
	}
	for route := range maps.Keys(bodies) {
		method, path, _ := strings.Cut(route, " ")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path+"?spaceID=doorspace&inviteID=222222255", strings.NewReader(bodies[route]+"   "))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://localhost:3000")
		routes[route](w, r.WithContext(facade.WithSneatDB(r.Context(), db)))
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", route, w.Code, w.Body)
		}
	}
}

// Somebody tried ten wrong PINs. The guest still sees the invite, and only the
// PIN has to wait.
func TestAnInviteCanBeSeenWhileItsPINWaits(t *testing.T) {
	facade4invitus.FreshTries(t)
	db := doorDB(t)
	invite := otherKinds(time.Now().UTC())["K7M4PXQ2B"]
	const code = "K7M4PXQ2B"
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, facade4invitus.NewInviteEntryWithDbo(code, invite).Record)
	}); err != nil {
		t.Fatal(err)
	}
	facade4invitusAccess(t, guestContacts{doorContacts{db: db}})
	asked := func(user string, pin string) error {
		_, err := facade4invitus.GetSpaceJoinInfo(facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), user),
			facade4invitus.JoinInfoRequest{InviteID: code, Pin: pin})
		return err
	}
	for i := range 10 {
		if err := asked(fmt.Sprint("user", i), fmt.Sprint(2000+i)); err == nil || strings.Contains(err.Error(), "too many") {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if err := asked("guest", "1234"); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("the PIN does not wait: %v", err)
	}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "guest")
	response, err := facade4invitus.GetPersonal(ctx, facade4invitus.GetPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "otherspace"}, InviteID: code})
	if err != nil || response.Invite == nil || response.Invite.Pin != "" {
		t.Errorf("the preview: %+v, %v", response, err)
	}
}

// guestContacts has the contact of every invited person.
type guestContacts struct{ doorContacts }

func (c guestContacts) RunReadonlySpaceContactsTx(ctx context.Context, _ facade.UserContext, _ dto4spaceus.SpaceRequest,
	worker func(context.Context, dal.ReadTransaction, facade4invitus.SpaceContactsSession) error) error {
	return c.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, tx, guestSession{})
	})
}

type guestSession struct{ doorSession }

func (guestSession) LoadMemberContact(context.Context, dal.ReadSession, string) (facade4invitus.MemberContact, error) {
	return anyContact{}, nil
}

func (guestSession) Contacts() map[string]*briefs4contactus.ContactBrief { return nil }

type anyContact struct{ facade4invitus.MemberContact }

func (anyContact) Record() record.Record { return nil }

func TestHideCode(t *testing.T) {
	cause := errors.New("no invites/K7M4PX")
	if facade4invitus.HideCode(nil, "K7M4PX") != nil || facade4invitus.HideCode(cause, "") != cause || facade4invitus.HideCode(cause, "other") != cause {
		t.Error("changed without a reason")
	}
	err := facade4invitus.HideCode(cause, "K7M4PX")
	if original, ok := err.(interface{ Original() error }); !ok || original.Original() != cause || err.Error() != "no invites/***" || !errors.Is(err, cause) {
		t.Error(err)
	}
}
