package facade4invitus_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/api4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/discount4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/api4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

const (
	roomCode    = "K7M4PX"
	noCode      = "222222"
	doorSpaceID = coretypes.SpaceID("doorspace")
	stranger    = "stranger" // owns doorSpaceID, and has nothing to do with the room
)

// firestoreLike answers for a missing record as Firestore does. Its not-found
// text differs from the one that this module makes.
type firestoreLike struct{ dal.DB }

func rpcNotFound(err error, r record.Record) error {
	if !record.IsNotFound(err) {
		return err
	}
	err = dal.NewErrNotFoundByKey(r.Key(), errors.New(`rpc error: code = NotFound desc = "`+r.Key().String()+`" not found`))
	r.SetError(err)
	return err
}

func (d firestoreLike) Get(ctx context.Context, r record.Record) error {
	return rpcNotFound(d.DB.Get(ctx, r), r)
}

func (d firestoreLike) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, firestoreLikeTx{tx})
	}, opts...)
}

type firestoreLikeTx struct{ dal.ReadwriteTransaction }

func (tx firestoreLikeTx) Get(ctx context.Context, r record.Record) error {
	return rpcNotFound(tx.ReadwriteTransaction.Get(ctx, r), r)
}

// doorContacts lets every caller into the contacts of doorSpaceID.
type doorContacts struct {
	facade4invitus.ContactusAccess
	db dal.DB
}

func (c doorContacts) RunSpaceContactsTx(ctx facade.ContextWithUser, _ dto4spaceus.SpaceRequest,
	worker func(facade.ContextWithUser, dal.ReadwriteTransaction, facade4invitus.SpaceContactsSession) error) error {
	return c.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(facade.NewContextWithUser(txCtx, ctx.User()), tx, doorSession{})
	})
}

func (c doorContacts) RunReadonlySpaceContactsTx(ctx context.Context, _ facade.UserContext, _ dto4spaceus.SpaceRequest,
	worker func(context.Context, dal.ReadTransaction, facade4invitus.SpaceContactsSession) error) error {
	return c.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, tx, doorSession{})
	})
}

type doorSession struct {
	facade4invitus.SpaceContactsSession
}

func (doorSession) Space() dbo4spaceus.SpaceEntry { return dbo4spaceus.NewSpaceEntry(doorSpaceID) }
func (doorSession) SpaceModuleRecordExists() bool { return true }
func (doorSession) GetRecords(ctx context.Context, tx dal.ReadSession, records ...record.Record) error {
	for _, r := range records {
		if err := tx.Get(ctx, r); err != nil && !record.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func roomInvite() *dbo4invitus.InviteDbo {
	return &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link",
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "host"}}},
		FromUserID: "host", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeHextlersRoom,
		TargetIDs: []string{"game"}, Product: dbo4invitus.HextlersProductID, Limit: 3,
		CreatedAt: time.Now().UTC(), Expires: time.Now().UTC().Add(time.Hour),
		Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "hextlers", RemoteAddr: "room-server"}},
	}
}

func doorDB(t *testing.T) dal.DB {
	t.Helper()
	now := time.Now()
	space := dbo4spaceus.NewSpaceEntry(doorSpaceID)
	space.Data.Type, space.Data.Title, space.Data.Status = coretypes.SpaceTypeGroup, "Doors", dbmodels.StatusActive
	space.Data.UserIDs, space.Data.Version = []string{stranger}, 1
	space.Data.CreatedAt, space.Data.CreatedBy = now, stranger
	space.Data.UpdatedAt, space.Data.UpdatedBy = now, stranger
	user := new(dbo4userus.UserDbo)
	user.Type, user.Status = briefs4contactus.ContactTypePerson, dbmodels.StatusActive
	user.Names = &person.NameFields{FirstName: "First", LastName: "Last"}
	user.Gender, user.AgeGroup, user.CountryID = "unknown", "unknown", with.UnknownCountryID
	user.CreatedAt, user.CreatedBy = now, stranger
	user.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	user.SetSpaceBrief(doorSpaceID, &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: "contact",
		Roles: []string{const4contactus.SpaceMemberRoleOwner}})
	db := sneatcoretesting.NewMemoryDB()
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []record.Record{space.Record, dbo4userus.NewUserEntryWithDbo(stranger, user).Record,
			facade4invitus.NewMassInviteEntryWithDbo(roomCode, roomInvite()).Record})
	}); err != nil {
		t.Fatal(err)
	}
	return firestoreLike{db}
}

// seen is everything that a caller learns from one door.
type seen struct {
	status              int
	text                string
	exists              string
	recordError         string
	changed             bool
	data                any
	found               int
	notFound, forbidden bool
}

func look(invite *dbo4invitus.InviteDbo, r record.Record, err error) seen {
	s := seen{text: fmt.Sprint(err), notFound: record.IsNotFound(err), forbidden: errors.Is(err, facade.ErrForbidden)}
	if invite != nil {
		s.data = *invite
	}
	if r != nil {
		func() {
			defer func() {
				if p := recover(); p != nil {
					s.exists = "panic"
				}
			}()
			s.exists = fmt.Sprint(r.Exists(), r.Data())
		}()
		s.recordError, s.changed = fmt.Sprint(r.Error()), r.HasChanged()
	}
	return s
}

func lookEntry(invite facade4invitus.InviteEntry, err error) seen {
	return look(invite.Data, invite.Record, err)
}

// A code is short. Whoever could learn at another door that it exists would
// guess past the limit of its product. So every function and route of this
// module is asked for a real code and for one that does not exist, and must
// answer the same.
//
// specscore: room-codes#ac:generic-doors
func TestEveryDoorHidesRoomCodes(t *testing.T) {
	everyDoorHides(t, hiddenCode{code: roomCode, absent: noCode, invite: roomInvite(), others: facade4invitus.ProductKinds{dbo4invitus.TargetTypeHextlersRoom}})
}

// hiddenCode is an invite whose code must look like absent, a code of the same
// length that does not exist. others are product kinds that do not lead to it.
type hiddenCode struct {
	code, absent string
	invite       *dbo4invitus.InviteDbo
	others       facade4invitus.ProductKinds
}

func everyDoorHides(t *testing.T, subject hiddenCode) {
	t.Helper()
	facade4invitus.FreshTries(t)
	db := doorDB(t)
	if subject.code != roomCode {
		if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, facade4invitus.NewMassInviteEntryWithDbo(subject.code, subject.invite).Record)
		}); err != nil {
			t.Fatal(err)
		}
	}
	targetType, target := subject.invite.TargetType, subject.invite.TargetIDs[0]
	facade4invitusAccess(t, doorContacts{db: db})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), stranger)
	discounts, err := discount4invitus.NewService(discount4invitus.Config{IDKey: make([]byte, referral4invitus.MinIDKeyLength)})
	if err != nil {
		t.Fatal(err)
	}
	const product = dbo4invitus.QnAStageProductID
	inTx := func(ask func(ctx context.Context, tx dal.ReadwriteTransaction) error) error {
		return db.RunReadwriteTransaction(ctx, ask)
	}
	claim := func(id, pin string, op facade4invitus.InviteClaimOperation) facade4invitus.ClaimInviteRequest {
		return facade4invitus.ClaimInviteRequest{InviteRequest: facade4invitus.InviteRequest{InviteID: id, Pin: pin}, Operation: op}
	}
	inSpace := dto4spaceus.SpaceRequest{SpaceID: doorSpaceID}

	doors := map[string]func(id string) seen{
		"GetInviteByID":         func(id string) seen { return look(facade4invitus.GetInviteByID(ctx, db, id)) },
		"GetPersonalInviteByID": func(id string) seen { return lookEntry(facade4invitus.GetPersonalInviteByID(ctx, db, id)) },
		"OpenInvite": func(id string) seen {
			return lookEntry(facade4invitus.OpenInvite(ctx, db, id, "", func(dbo4invitus.InviteDbo) bool { return true }))
		},
		"GetPersonal": func(id string) seen {
			response, err := facade4invitus.GetPersonal(ctx, facade4invitus.GetPersonalInviteRequest{SpaceRequest: inSpace, InviteID: id})
			return look(response.Invite, nil, err)
		},
		"GetSpaceJoinInfo": func(id string) seen {
			response, err := facade4invitus.GetSpaceJoinInfo(ctx, facade4invitus.JoinInfoRequest{InviteID: id, Pin: "1234"})
			s := look(nil, nil, err)
			s.data = response
			return s
		},
		"GetSpaceJoinInfo without a PIN": func(id string) seen {
			response, err := facade4invitus.GetSpaceJoinInfo(ctx, facade4invitus.JoinInfoRequest{InviteID: id})
			s := look(nil, nil, err)
			s.data = response
			return s
		},
		"ClaimPersonalInvite without a PIN": func(id string) seen {
			response, err := facade4invitus.ClaimPersonalInvite(ctx, facade4invitus.ClaimPersonalInviteRequest{SpaceRequest: inSpace,
				ClaimInviteRequest: claim(id, "", facade4invitus.InviteClaimOperationAccept)})
			return lookEntry(response.Invite, err)
		},
		"Get":  func(id string) seen { return lookEntry(subject.others.Get(ctx, db, id)) },
		"Open": func(id string) seen { return lookEntry(subject.others.Open(ctx, db, id, "")) },
		"Claim": func(id string) seen {
			return lookEntry(subject.others.Claim(ctx, claim(id, "", facade4invitus.InviteClaimOperationAccept)))
		},
		"SetStatus": func(id string) seen {
			return lookEntry(subject.others.SetStatus(ctx, id, "", dbo4invitus.InviteStatusRevoked))
		},
		"ClaimInvite": func(id string) seen {
			return lookEntry(facade4invitus.ClaimInvite(ctx, claim(id, "1234", facade4invitus.InviteClaimOperationAccept)))
		},
		"ClaimInvite without a PIN": func(id string) seen {
			return lookEntry(facade4invitus.ClaimInvite(ctx, claim(id, "", facade4invitus.InviteClaimOperationAccept)))
		},
		"ClaimInvite to decline": func(id string) seen {
			return lookEntry(facade4invitus.ClaimInvite(ctx, claim(id, "", facade4invitus.InviteClaimOperationDecline)))
		},
		"ClaimPersonalInvite": func(id string) seen {
			response, err := facade4invitus.ClaimPersonalInvite(ctx, facade4invitus.ClaimPersonalInviteRequest{SpaceRequest: inSpace,
				ClaimInviteRequest: claim(id, "1234", facade4invitus.InviteClaimOperationAccept)})
			return lookEntry(response.Invite, err)
		},
		"ClaimPersonalInviteWithOptions": func(id string) seen {
			response, err := facade4invitus.ClaimPersonalInviteWithOptions(ctx, facade4invitus.ClaimPersonalInviteRequest{SpaceRequest: inSpace,
				ClaimInviteRequest: claim(id, "1234", facade4invitus.InviteClaimOperationDecline)}, facade4invitus.AllowGate("gate"))
			return lookEntry(response.Invite, err)
		},
		"SetInviteStatus": func(id string) seen {
			return lookEntry(facade4invitus.SetInviteStatus(ctx, id, "", dbo4invitus.InviteStatusRevoked))
		},
		"SetInviteStatus from another": func(id string) seen {
			return lookEntry(facade4invitus.SetInviteStatus(ctx, id, dbo4invitus.InviteStatusSent, dbo4invitus.InviteStatusRevoked))
		},
		"RevokeSpaceInvites": func(id string) seen {
			response, err := facade4invitus.RevokeSpaceInvites(ctx, facade4invitus.RevokeSpaceInvitesRequest{SpaceRequest: inSpace, InviteID: id})
			s := look(nil, nil, err)
			s.found = response.RevokedCount
			return s
		},
		"CreateMassInviteWithID": func(id string) seen {
			response, err := facade4invitus.CreateMassInviteWithID(ctx, id, facade4invitus.CreateMassInviteRequest{Invite: *roomInvite()},
				func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} })
			return lookEntry(response.Invite, err)
		},
		"ReadFirstDiscountTx": func(id string) (s seen) {
			_ = inTx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				state, err := discounts.ReadFirstDiscountTx(ctx, tx, product, stranger, id)
				s = look(state.Invite, nil, errors.Join(err, state.Check(time.Now())))
				return nil
			})
			return s
		},
		"PeekFirstDiscount": func(id string) seen {
			state, err := discounts.PeekFirstDiscount(ctx, product, stranger, id)
			return look(state.Invite, nil, errors.Join(err, state.Check(time.Now())))
		},
		"AdminCodeClaims": func(id string) seen {
			claims, err := discounts.AdminCodeClaims(ctx, id, 1)
			s := look(nil, nil, err)
			s.found = len(claims)
			return s
		},
		"AdminRevokeDiscount": func(id string) seen { return lookEntry(discounts.AdminRevokeDiscount(ctx, product, id)) },
		"RevokeDiscount":      func(id string) seen { return lookEntry(discounts.RevokeDiscount(ctx, product, id)) },
		"CountCodeClaims":     func(id string) seen { return look(nil, nil, discounts.CountCodeClaims(ctx, db, id, time.Minute)) },
		"CountCodeClaimsTask": func(id string) seen { return look(nil, nil, discounts.CountCodeClaimsTask(ctx, id)) },
		"ReadFreeShowsTx": func(id string) (s seen) {
			_ = inTx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				s = lookEntry(discounts.ReadFreeShowsTx(ctx, tx, id))
				return nil
			})
			return s
		},
		"AdminRevokeFreeShows": func(id string) seen { return look(nil, nil, discounts.AdminRevokeFreeShows(ctx, product, id)) },
		"ReferralCodes": func(id string) seen {
			return look(nil, nil, referral4invitus.ReferralCodes{{Code: id, At: time.Now()}}.Validate())
		},
	}
	// These list invites, so the question is the target instead of the code.
	targets := map[string]string{subject.code: target, subject.absent: "no-target"}
	list := func(ask func(room string) (int, error)) func(id string) seen {
		return func(id string) seen {
			room := targets[id]
			n, err := ask(room)
			s := look(nil, nil, err)
			s.found = n
			return s
		}
	}
	doors["ListInvitesByTargetID"] = list(func(room string) (int, error) {
		invites, err := facade4invitus.ListInvitesByTargetID(ctx, targetType, room, 10)
		return len(invites), err
	})
	doors["List"] = list(func(room string) (int, error) {
		invites, err := subject.others.List(ctx, targetType, room, 10)
		return len(invites), err
	})
	doors["GetPendingInviteForTarget"] = func(id string) seen {
		return lookEntry(facade4invitus.GetPendingInviteForTarget(ctx, "host", "", targetType, targets[id]))
	}
	doors["AdminListDiscounts"] = list(func(string) (int, error) {
		invites, err := discounts.AdminListDiscounts(ctx, product, 10)
		return len(invites), err
	})
	doors["AdminListFreeShows"] = list(func(string) (int, error) {
		invites, err := discounts.AdminListFreeShows(ctx, product, 10)
		return len(invites), err
	})

	body := map[string]string{
		"GET /v0/invites/personal_invite?spaceID=doorspace&inviteID={code}": `   {}`,
		"POST /v0/invites/accept_personal_invite":                           `{"spaceID":"doorspace","inviteID":"{code}","pin":"1234","operation":"accept"}`,
		"POST /v0/invites/decline_personal_invite":                          `{"spaceID":"doorspace","inviteID":"{code}","pin":"1234","operation":"decline"}`,
		"POST /v0/invites/revoke_space_invites":                             `{"spaceID":"doorspace","inviteID":"{code}"}`,
		"POST /v0/space/join_info?id={code}":                                `{"pin":"1234"}`,
		"POST /v0/space/join_info":                                          `{"inviteID":"{code}","pin":"1234"}`,
		"POST /v0/invites/record_referral_codes": `{"expectedUserID":"stranger","productID":"committedme",` +
			`"codes":[{"code":"{code}","at":"2026-12-31T00:00:00Z"}]}`,
	}
	noInviteID := map[string]string{
		"POST /v0/invites/create_invite_for_member": "makes its own ID",
		"GET /v0/invites/invite_link_for_member":    "makes its own ID",
		"POST /v0/invites/create_mass_invite":       "makes its own ID, and the product-owned types are refused",
		"POST /v0/invites/my_referral_link":         "the caller's own code",
	}
	routes := inviteRoutes(t, db)
	for request, text := range body {
		method, target, _ := strings.Cut(request, " ")
		path, _, _ := strings.Cut(target, "?")
		handler := routes[method+" "+path]
		if handler == nil {
			t.Fatalf("no route %s", request)
		}
		doors[request] = func(id string) seen {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, strings.ReplaceAll(target, "{code}", id), strings.NewReader(strings.ReplaceAll(text, "{code}", id)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "http://localhost:3000")
			handler(w, r.WithContext(facade.WithSneatDB(r.Context(), db)))
			return seen{status: w.Code, text: w.Body.String()}
		}
		noInviteID[method+" "+path] = "asked above"
	}
	for route := range routes {
		if strings.Contains(route, "/invites/") && noInviteID[route] == "" {
			t.Errorf("new route %s: ask it for a room code here", route)
		}
	}
	everyDoorIsKnown(t, doors)

	before := storedCode(t, db, subject.code)
	for name, ask := range doors {
		facade4invitus.FreshTries(t)
		hidden := ask(subject.code)
		facade4invitus.FreshTries(t)
		absent := ask(subject.absent)
		if strings.Contains(hidden.text, subject.code) && !strings.Contains(name, "Discount") && !strings.Contains(name, "FreeShows") && !strings.Contains(name, "CodeClaims") {
			t.Errorf("%s: the answer repeats the code: %s", name, hidden.text)
		}
		hidden.text = strings.ReplaceAll(hidden.text, subject.code, subject.absent)
		hidden.recordError = strings.ReplaceAll(hidden.recordError, subject.code, subject.absent)
		if !reflect.DeepEqual(hidden, absent) {
			t.Errorf("%s tells a code of %s from nothing:\n%+v\n%+v", name, targetType, hidden, absent)
		}
		if absent.status == http.StatusOK || absent.status == http.StatusUnauthorized || absent.found != 0 {
			t.Errorf("%s was not really asked: %+v", name, absent)
		}
	}
	if after := storedCode(t, db, subject.code); !reflect.DeepEqual(before, after) {
		t.Fatalf("a door changed the code of %s:\n%+v\n%+v", targetType, before, after)
	}
}

func storedCode(t *testing.T, db dal.DB, code string) dbo4invitus.InviteDbo {
	t.Helper()
	entry := facade4invitus.NewMassInviteEntry(code)
	if err := db.Get(context.Background(), entry.Record); err != nil {
		t.Fatal(err)
	}
	return *entry.Data
}

func facade4invitusAccess(t *testing.T, access facade4invitus.ContactusAccess) {
	t.Helper()
	facade4invitus.RegisterContactusAccess(access)
	t.Cleanup(func() { facade4invitus.RegisterContactusAccess(nil) })
}

// inviteRoutes collects all routes of the two modules that take an invite ID.
func inviteRoutes(t *testing.T, db dal.DB) map[string]http.HandlerFunc {
	t.Helper()
	previous := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previous })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: stranger}, nil
	}
	routes := map[string]http.HandlerFunc{}
	handle := func(method, path string, handler http.HandlerFunc) { routes[method+" "+path] = handler }
	api4invitus.RegisterHttpRoutes(handle)
	api4invitus.RegisterAccountReferralRoute(handle, db, func(*sneatauth.Token) bool { return true },
		func(context.Context, dal.ReadSession, string, string, referral4invitus.ReferralCodes, time.Time) (referral4invitus.Writer, error) {
			return nil, errors.New("a room code passed for a referral code")
		})
	api4spaceus.RegisterHttpRoutes(handle)
	return routes
}

// withoutInviteID are the functions that nobody can ask for an invite by its
// ID. A new exported function that takes a context belongs here with a reason,
// or in the table above.
var withoutInviteID = map[string]string{
	"GetInviteByInlineQueryID": "finds by a Telegram query, see TestQueriesNeverReturnARoomCode",
	"InviteEmailSubject":       "renders", "InviteSmsText": "renders", "RenderInviteEmail": "renders",
	"CreateOrReuseInviteToContact": "makes its own ID", "CreateMassInvite": "makes its own ID",
	"CreateMassInviteOnce": "takes the codes that the product derives", "Find": "takes the codes that the product derives",
	"HasPendingSpaceInvitesInSession": "asks for a Space", "RevokePendingSpaceInvites": "asks for a Space",
	"SendInviteEmail": "sends", "SendInviteSms": "sends",
	"CreateDiscountCode": "makes its own ID", "CreateFreeShows": "makes its own ID", "MintVoucher": "makes its own ID",
	"ListQnAStageDiscounts": "the caller's own", "AdminUserDiscount": "asks for a person",
	"AcceptFreeShowsTx": "takes what ReadFreeShowsTx read", "ReserveFirstDiscount": "takes what ReadFirstDiscountTx read",
	"ConsumeFirstDiscount": "takes what ReadFirstDiscountTx read", "ReleaseFirstDiscount": "takes what ReadFirstDiscountTx read",
	"FixReferrerFromDiscount": "takes what ReadFirstDiscountTx read", "MarkFirstPurchase": "takes what ReadFirstDiscountTx read",
	"RunFixPoint": "takes referral codes, whose shape is checked", "EnqueueCodeCount": "takes what ReadFirstDiscountTx read",
	"Get":    "referral4invitus reads referral codes with it, whose shape is checked",
	"ReadTx": "asks for a person", "WriteTx": "asks for a person",
	"FixedCodeRecording": "asks for a person", "WithSharedRecord": "asks for a person",
}

func everyDoorIsKnown(t *testing.T, doors map[string]func(string) seen) {
	t.Helper()
	set := token.NewFileSet()
	for _, dir := range []string{".", "../discount4invitus", "../referral4invitus"} {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(names) == 0 {
			t.Fatalf("no source in %s: %v", dir, err)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(set, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, declaration := range file.Decls {
				f, ok := declaration.(*ast.FuncDecl)
				if !ok || !f.Name.IsExported() || f.Type.Params.NumFields() == 0 || len(f.Type.Params.List[0].Names) == 0 ||
					!strings.Contains(strings.ToLower(f.Type.Params.List[0].Names[0].Name), "ctx") {
					continue
				}
				if doors[f.Name.Name] == nil && withoutInviteID[f.Name.Name] == "" {
					t.Errorf("%s: %s is new here: ask it for a room code", name, f.Name.Name)
				}
			}
		}
	}
}

// A query cannot find a room code in a valid database: the record has neither
// an inline query nor a Space. The two functions still refuse it.
func TestQueriesNeverReturnARoomCode(t *testing.T) {
	invite := roomInvite()
	invite.InlineQueryID = "query"
	db := oneRecord{r: facade4invitus.NewMassInviteEntryWithDbo(roomCode, invite).Record}
	got, err := facade4invitus.GetInviteByInlineQueryID(context.Background(), db, "query")
	if !errors.Is(err, record.ErrRecordNotFound) || !reflect.DeepEqual(got, facade4invitus.InviteEntry{}) {
		t.Fatalf("found %+v, %v", got, err)
	}
	got, err = facade4invitus.NewService(db).GetPendingInviteForTarget(context.Background(), "host", "", dbo4invitus.TargetTypeHextlersRoom, "game")
	if err != nil || !reflect.DeepEqual(got, facade4invitus.InviteEntry{}) {
		t.Fatalf("found %+v, %v", got, err)
	}
}

type oneRecord struct {
	dal.DB
	r record.Record
}

func (s oneRecord) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return dal.NewRecordsReader([]record.Record{s.r}), nil
}
