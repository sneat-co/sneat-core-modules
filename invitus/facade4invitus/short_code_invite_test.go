package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

const long, short = dbo4invitus.LongInviteIDLength, dbo4invitus.AccessCodeLength

// The rule before new invites get a short code, and after.
var (
	longRule  = dbo4invitus.CodeRule{PIN: dbo4invitus.PINRequired, Length: long, Other: short}
	shortRule = dbo4invitus.CodeRule{PIN: dbo4invitus.PINNone, Length: short, Other: long}
)

func groupCode(length, n int) string {
	if length == long {
		return fmt.Sprintf("mi_%032d", n)
	}
	return fmt.Sprintf("K7M4PXQ2%d", n+2)
}

type onceTest struct {
	*testing.T
	ctx     facade.ContextWithUser
	db      dal.DB
	request CreateMassInviteRequest
	codes   InviteCodes
}

func newOnceTest(t *testing.T) *onceTest {
	t.Helper()
	ctx, s, _, request := reservedInviteFixture(t)
	request.Invite.TargetType, request.Invite.TargetIDs = dbo4invitus.TargetTypeCMGroup, []string{"g1", "inviter-uid"}
	request.Invite.Expires = time.Time{}
	return &onceTest{t, facade.NewContextWithUserID(facade.WithSneatDB(ctx, s.db), "inviter-uid"), s.db, request, InviteCodes{Of: groupCode, Max: 4}}
}

func (t *onceTest) make(rule dbo4invitus.CodeRule, group string) (CreateInviteResponse, error) {
	codes, request := t.codes, t.request
	codes.Rule = rule
	request.Invite.TargetIDs, request.Invite.Pin = []string{group, "inviter-uid"}, ""
	if rule.PIN == dbo4invitus.PINRequired {
		request.Invite.Pin = "abcdefghjk"
	}
	return CreateMassInviteOnce(t.ctx, codes, request, remoteClientInfo)
}

func (t *onceTest) want(rule dbo4invitus.CodeRule, group, code string) {
	t.Helper()
	got, err := t.make(rule, group)
	if err != nil || got.Invite.ID != code || (got.Invite.Data.Pin == "") != (len(code) == short) {
		t.Fatalf("want %s for %s, got %s %+v, %v", code, group, got.Invite.ID, got.Invite.Data, err)
	}
}

func (t *onceTest) end(code string) {
	t.Helper()
	if _, err := (ProductKinds{dbo4invitus.TargetTypeCMGroup}).SetStatus(t.ctx, code, "", dbo4invitus.InviteStatusRevoked); err != nil {
		t.Fatal(err)
	}
}

func (t *onceTest) find(group string) (codes []string) {
	t.Helper()
	like := t.request.Invite
	like.TargetIDs = []string{group, "inviter-uid"}
	all := t.codes
	all.Rule = longRule
	invites, err := all.Find(t.ctx, t.db, like)
	if err != nil {
		t.Fatal(err)
	}
	for _, invite := range invites {
		codes = append(codes, invite.ID)
	}
	return codes
}

func TestCreateMassInviteOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		a, b   dbo4invitus.CodeRule
		length int
	}{{"from long to short", longRule, shortRule, long}, {"and back", shortRule, longRule, short}} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOnceTest(t)
			first := groupCode(tc.length, 0)
			o.want(tc.a, "g1", first)
			o.want(tc.b, "g1", first)
			o.want(tc.a, "g1", first)

			// Ended: it stays the only one, or the next one follows it.
			o.end(first)
			if got, err := o.make(tc.b, "g1"); err != nil || got.Invite.ID != first || got.Invite.Data.Status != dbo4invitus.InviteStatusRevoked {
				t.Fatal(got, err)
			}
			o.codes.Renew = true
			next := groupCode(tc.b.Length, 1)
			o.want(tc.b, "g1", next)
			o.want(tc.a, "g1", next)
			if got := fmt.Sprint(o.find("g1")); got != fmt.Sprint([]string{first, next}) {
				t.Error("Find", got)
			}
		})
	}
}

func TestCreateMassInviteOnce_TakenCode(t *testing.T) {
	o := newOnceTest(t)
	o.want(shortRule, "g1", groupCode(short, 0))
	o.want(shortRule, "g2", groupCode(short, 1))
	o.want(longRule, "g3", groupCode(long, 0)) // the long one is free
	for _, rule := range []dbo4invitus.CodeRule{longRule, shortRule} {
		o.want(rule, "g1", groupCode(short, 0))
		o.want(rule, "g2", groupCode(short, 1))
		o.want(rule, "g3", groupCode(long, 0))
	}
	o.want(shortRule, "g4", groupCode(short, 2))
	o.want(shortRule, "g5", groupCode(short, 3))
	if got, err := o.make(shortRule, "g6"); !errors.Is(err, ErrInviteCodeTaken) || got.Invite.Data != nil {
		t.Error("no code is left", got, err)
	}
	if got := fmt.Sprint(o.find("g2")); got != fmt.Sprint([]string{groupCode(short, 1)}) {
		t.Error("Find", got)
	}
}

func TestCreateMassInviteOnce_OtherTerms(t *testing.T) {
	o := newOnceTest(t)
	o.want(dbo4invitus.CodeRule{PIN: dbo4invitus.PINRequired, Length: long}, "g1", groupCode(long, 0)) // one form
	o.request.Invite.Message = "other terms"
	if got, err := o.make(shortRule, "g1"); !errors.Is(err, ErrReservedInviteConflict) || got.Invite.ID != groupCode(long, 0) {
		t.Error(got, err)
	}
}

// Two servers with different rules at the same time make one invite.
func TestCreateMassInviteOnce_Concurrent(t *testing.T) {
	o := newOnceTest(t)
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Go(func() {
			rule := longRule
			if i%2 == 0 {
				rule = shortRule
			}
			got, err := o.make(rule, "g1")
			if err != nil {
				t.Error(err)
			}
			ids[i] = got.Invite.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatal("more than one invite", ids)
		}
	}
}

func TestCreateMassInviteOnce_Refusals(t *testing.T) {
	o := newOnceTest(t)
	codes := o.codes
	codes.Rule = longRule
	o.request.Invite.Pin = ""
	if _, err := CreateMassInviteOnce(o.ctx, codes, o.request, remoteClientInfo); err == nil || !strings.Contains(err.Error(), "pin") {
		t.Error("the rule asks for a PIN", err)
	}
	bad := o.request
	bad.Invite.Status = dbo4invitus.InviteStatusSent
	if _, err := CreateMassInviteOnce(o.ctx, codes, bad, remoteClientInfo); err == nil {
		t.Error("only a pending invite can be made")
	}
	code := groupCode(long, 0)
	broken := failedReads{o.db}
	o.ctx = facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), broken), "inviter-uid")
	if _, err := o.make(longRule, "g1"); err == nil || strings.Contains(err.Error(), code) {
		t.Error("a failed read", err)
	}
	if _, err := codes.Find(o.ctx, broken, o.request.Invite); err == nil {
		t.Error("a failed read")
	}
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errors.New("no database") })
	o.ctx = facade.NewContextWithUserID(noDB, "inviter-uid")
	if _, err := o.make(longRule, "g1"); err == nil {
		t.Error("no database")
	}
}

type failedReads struct{ dal.DB }

func (failedReads) Get(_ context.Context, r record.Record) error {
	return fmt.Errorf("can not read %v", r.Key())
}

func (d failedReads) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, failedTxReads{tx})
	}, options...)
}

type failedTxReads struct{ dal.ReadwriteTransaction }

func (failedTxReads) Get(_ context.Context, r record.Record) error {
	return fmt.Errorf("can not read %v", r.Key())
}

func TestInviteEnded(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		invite dbo4invitus.InviteDbo
		want   bool
	}{
		{dbo4invitus.InviteDbo{Status: dbo4invitus.InviteStatusPending}, false},
		{dbo4invitus.InviteDbo{Status: dbo4invitus.InviteStatusRevoked}, true},
		{dbo4invitus.InviteDbo{Status: dbo4invitus.InviteStatusExpired}, true},
		{dbo4invitus.InviteDbo{InviteBase: dbo4invitus.InviteBase{}, Expires: now.Add(time.Second)}, false},
		{dbo4invitus.InviteDbo{InviteBase: dbo4invitus.InviteBase{}, Expires: now}, true},
	} {
		if InviteEnded(tc.invite, now) != tc.want {
			t.Errorf("%+v", tc.invite)
		}
	}
}

func TestCreateMassInviteWithID_ShortCode(t *testing.T) {
	o := newOnceTest(t)
	code := groupCode(short, 0)
	create := func(id string) (CreateInviteResponse, error) {
		return CreateMassInviteWithID(o.ctx, id, o.request, remoteClientInfo)
	}
	for _, id := range []string{"K7M4PXQ", "K7M4PXQ2", "K7M4PXQ2RT", "k7m4pxq2r", "AEIOU0123"} {
		if _, err := create(id); err == nil {
			t.Error("not a code of a group invite was accepted", id)
		}
	}
	for range 2 {
		if got, err := create(code); err != nil || got.Invite.ID != code {
			t.Fatal(got, err)
		}
	}
	o.request.Invite.Message = "other terms"
	if _, err := create(code); !errors.Is(err, ErrReservedInviteConflict) {
		t.Error("the same invitation with other terms", err)
	}
	o.request.Invite.TargetIDs = []string{"g2", "inviter-uid"}
	if _, err := create(code); !errors.Is(err, ErrInviteCodeTaken) {
		t.Error("the code of another invitation", err)
	}
}

func TestNewReservedCode(t *testing.T) {
	for _, length := range []int{long, short} {
		if code, err := NewReservedCode(length); err != nil || len(code) != length || !dbo4invitus.IsMassInviteCode(code) {
			t.Error(code, err)
		}
	}
}

func TestPINRuleOfCreateMassInvite(t *testing.T) {
	o := newOnceTest(t)
	o.request.Invite.TargetType, o.request.Invite.TargetIDs = dbo4invitus.TargetTypeCommitment, []string{"goal", "referee", "accept"}
	o.request.Invite.Pin = ""
	SetNeedsPIN(t, true)
	if _, err := CreateMassInvite(o.ctx, o.request, remoteClientInfo); err == nil || !strings.Contains(err.Error(), "pin") {
		t.Error("made without a PIN", err)
	}
	SetNeedsPIN(t, false)
	got, err := CreateMassInvite(o.ctx, o.request, remoteClientInfo)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = GetInviteByID(o.ctx, o.db, got.Invite.ID); !record.IsNotFound(err) {
		t.Error("only the product reads an invite without a PIN", err)
	}
	if _, err = (ProductKinds{dbo4invitus.TargetTypeCommitment}).Get(o.ctx, o.db, got.Invite.ID); err != nil {
		t.Error(err)
	}
}
