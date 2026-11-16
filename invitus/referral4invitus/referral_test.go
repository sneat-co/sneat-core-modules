package referral4invitus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
)

// The join hook must satisfy facade4invitus's hook type exactly.
var _ facade4invitus.JoinInviteReferralHook = facade4invitus.JoinInviteReferralHook(nil)

var (
	testKey = []byte(strings.Repeat("k", MinIDKeyLength))
	t0      = time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
)

// fakeReader serves invites by ID; every other ReadSession method is unused.
type fakeReader struct {
	dal.ReadSession
	invites map[string]dbo4invitus.InviteDbo
	err     error
	reads   int
}

func (f *fakeReader) Get(_ context.Context, r record.Record) error {
	f.reads++
	if f.err != nil {
		return f.err
	}
	inv, ok := f.invites[r.Key().ID.(string)]
	if !ok {
		return record.ErrRecordNotFound
	}
	*r.Data().(*dbo4invitus.InviteDbo) = inv
	return nil
}

func referral(productID, referrerID string) dbo4invitus.InviteDbo {
	return dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link"},
		Status:     dbo4invitus.InviteStatusSent,
		TargetType: dbo4invitus.TargetTypeReferral,
		TargetIDs:  []string{productID, referrerID},
	}
}

func codeOf(referrerID string, at time.Time) ReferralCode {
	return ReferralCode{Code: InviteID(testKey, "askstage", referrerID), Source: "x", At: at}
}

func readerWith(referrers ...string) *fakeReader {
	f := &fakeReader{invites: map[string]dbo4invitus.InviteDbo{}}
	for _, r := range referrers {
		f.invites[InviteID(testKey, "askstage", r)] = referral("askstage", r)
	}
	return f
}

// fakeStore keeps one record and counts calls.
type fakeStore struct {
	rec             Record
	readErr, wrErr  error
	reads, writes   int
	userID, product string
}

func (s *fakeStore) ReadTx(_ context.Context, _ dal.ReadSession, userID, productID string) (Record, error) {
	s.reads++
	return s.rec, s.readErr
}

func (s *fakeStore) WriteTx(_ context.Context, _ dal.ReadwriteTransaction, userID, productID string, r Record) error {
	s.writes++
	s.userID, s.product, s.rec = userID, productID, r
	return s.wrErr
}

func config(store Store) Config {
	c := Config{IDKey: testKey, Products: []string{"askstage"}}
	if store != nil {
		c.Store = store
	}
	return c
}

func TestInviteID_StableReservedFormatAndKeyed(t *testing.T) {
	a := InviteID(testKey, "askstage", "u1")
	if a != InviteID(testKey, "askstage", "u1") {
		t.Fatal("the same inputs must give the same ID")
	}
	if err := (ReferralCode{Code: a, At: t0}).Validate(); err != nil {
		t.Fatalf("the ID must be a valid referral code: %v", err)
	}
	for _, other := range []string{
		InviteID(testKey, "askstage", "u2"),
		InviteID(testKey, "committedme", "u1"),
		InviteID([]byte(strings.Repeat("x", MinIDKeyLength)), "askstage", "u1"),
		InviteID(testKey, "asks", "tageu1"), // length prefixes keep fields apart
	} {
		if other == a {
			t.Errorf("distinct inputs gave the same ID %s", a)
		}
	}
}

func TestConfig_Validate(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  Config
		want string
	}{
		"short key":   {Config{IDKey: []byte("short"), Products: []string{"askstage"}}, "key"},
		"no products": {Config{IDKey: testKey}, "product"},
		"bad product": {Config{IDKey: testKey, Products: []string{"Ask Stage"}}, "productID"},
		"duplicate":   {Config{IDKey: testKey, Products: []string{"askstage", "askstage"}}, "distinct"},
	} {
		if _, err := NewFixPoint(tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("fix point %s: want %q, got %v", name, tc.want, err)
		}
		if _, err := NewJoinInviteHook(tc.cfg, JoinPorts{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("join hook %s: want %q, got %v", name, tc.want, err)
		}
	}
}

func TestFixPoint_LastValidCodeIsFixedWithAllCandidates(t *testing.T) {
	store := &fakeStore{rec: Record{Candidates: []Candidate{joinCandidate("rJoin", t0.Add(-time.Hour))}}}
	fix, err := NewFixPoint(config(store))
	if err != nil {
		t.Fatal(err)
	}
	f := readerWith("rA", "rB")
	codes := ReferralCodes{codeOf("rA", t0), codeOf("rB", t0.Add(time.Minute))}
	write, err := fix(context.Background(), f, "askstage", "creator", codes, t0)
	if err != nil || write == nil {
		t.Fatalf("want a writer, got %v", err)
	}
	if err = write(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if store.rec.Fixed == nil || store.rec.Fixed.ReferrerID != "rB" || store.userID != "creator" || store.product != "askstage" {
		t.Fatalf("the last valid code must be fixed: %+v", store.rec.Fixed)
	}
	if len(store.rec.Candidates) != 3 || f.reads != 2 {
		t.Fatalf("all candidates kept, one read per code: %d candidates, %d reads", len(store.rec.Candidates), f.reads)
	}
}

func TestFixPoint_ServerJoinCandidateCanWin(t *testing.T) {
	store := &fakeStore{rec: Record{Candidates: []Candidate{joinCandidate("rJoin", t0.Add(time.Hour))}}}
	fix, _ := NewFixPoint(config(store))
	write, _ := fix(context.Background(), readerWith("rA"), "askstage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
	_ = write(context.Background(), nil)
	if store.rec.Fixed.ReferrerID != "rJoin" || store.rec.Fixed.Kind != CandidateJoin {
		t.Fatalf("a later join invite wins under the same rule: %+v", store.rec.Fixed)
	}
}

func TestFixPoint_NothingToWrite(t *testing.T) {
	fixedRec := Record{FixedAt: t0, Fixed: &Candidate{Kind: CandidateJoin, ReferrerID: "old", Source: JoinSource, At: t0}}
	valid := ReferralCodes{codeOf("rA", t0)}
	unwired, _ := NewFixPoint(config(nil))
	for name, tc := range map[string]struct {
		fix     FixPoint
		product string
		codes   ReferralCodes
	}{
		"store not wired (owner has not approved the fields)": {unwired, "askstage", valid},
		"product not configured":                              {mustFix(&fakeStore{}), "committedme", valid},
		"already fixed":                                       {mustFix(&fakeStore{rec: fixedRec}), "askstage", valid},
	} {
		write, err := tc.fix(context.Background(), readerWith("rA"), tc.product, "creator", tc.codes, t0)
		if err != nil || write != nil {
			t.Errorf("%s: want nothing, got writer=%v err=%v", name, write != nil, err)
		}
	}
}

func mustFix(store Store) FixPoint {
	f, _ := NewFixPoint(config(store))
	return f
}

func TestFixPoint_Failures(t *testing.T) {
	valid := ReferralCodes{codeOf("rA", t0)}
	if _, err := mustFix(&fakeStore{readErr: errors.New("down")})(context.Background(), readerWith("rA"), "askstage", "c", valid, t0); err == nil {
		t.Error("a failed record read must fail")
	}
	if _, err := mustFix(&fakeStore{})(context.Background(), &fakeReader{err: errors.New("down")}, "askstage", "c", valid, t0); err == nil {
		t.Error("a failed code read must fail")
	}
	write, _ := mustFix(&fakeStore{wrErr: errors.New("down")})(context.Background(), readerWith("rA"), "askstage", "c", valid, t0)
	if err := write(context.Background(), nil); err == nil {
		t.Error("a failed write must fail")
	}
	bad := &fakeStore{rec: Record{Candidates: []Candidate{{Kind: "x", ReferrerID: "r", At: t0}}}}
	write, _ = mustFix(bad)(context.Background(), readerWith("rA"), "askstage", "c", valid, t0)
	if err := write(context.Background(), nil); err == nil || bad.writes != 0 {
		t.Error("an invalid record must never be written")
	}
}

func TestResolveCodes_SkipsInvalidCodes(t *testing.T) {
	f := readerWith()
	add := func(referrer string, mutate func(*dbo4invitus.InviteDbo)) ReferralCode {
		inv := referral("askstage", referrer)
		mutate(&inv)
		id := InviteID(testKey, "askstage", referrer)
		f.invites[id] = inv
		return ReferralCode{Code: id, At: t0}
	}
	f.invites["mi_"+strings.Repeat("f", 32)] = referral("askstage", "rF")
	codes := ReferralCodes{
		{Code: "mi_" + strings.Repeat("n", 32), At: t0}, // not found
		{Code: "mi_" + strings.Repeat("f", 32), At: t0}, // ID is not the MAC of its targets
		add("creator", func(*dbo4invitus.InviteDbo) {}), // own code
		add("rRev", func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked }),
		add("rExp", func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusExpired }),
		add("rOld", func(v *dbo4invitus.InviteDbo) { v.Expires = t0 }),
		add("rPers", func(v *dbo4invitus.InviteDbo) { v.Type = dbo4invitus.InviteTypePersonal }),
		add("rCM", func(v *dbo4invitus.InviteDbo) { v.TargetType = dbo4invitus.TargetTypeCMReferral }),
		add("rShort", func(v *dbo4invitus.InviteDbo) { v.TargetIDs = v.TargetIDs[:1] }),
		add("rOther", func(v *dbo4invitus.InviteDbo) { v.TargetIDs[0] = "committedme" }),
		add("rLive", func(v *dbo4invitus.InviteDbo) { v.Expires = t0.Add(time.Hour) }),
	}
	got, err := resolveCodes(context.Background(), f, testKey, "askstage", "creator", codes, t0)
	if err != nil || len(got) != 1 || got[0].ReferrerID != "rLive" {
		t.Fatalf("only the live code is valid: %+v, %v", got, err)
	}
}

func joinPorts(product string, isNew bool, newErr error) JoinPorts {
	return JoinPorts{
		ProductOf: func(dbo4invitus.InviteDbo) (string, bool) { return product, product != "" },
		IsNewToProduct: func(context.Context, dal.ReadSession, string, string) (bool, error) {
			return isNew, newErr
		},
	}
}

func joinInvite(from string) dbo4invitus.InviteDbo {
	return dbo4invitus.InviteDbo{FromUserID: from, TargetType: dbo4invitus.TargetTypeCMGroup}
}

func TestJoinInviteHook_AddsInviterAsCandidate(t *testing.T) {
	store := &fakeStore{}
	hook, err := NewJoinInviteHook(config(store), joinPorts("askstage", true, nil))
	if err != nil {
		t.Fatal(err)
	}
	write, err := hook(context.Background(), nil, joinInvite("inviter"), "newcomer", t0)
	if err != nil || write == nil {
		t.Fatalf("want a writer, got %v", err)
	}
	if err = write(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	c := store.rec.Candidates
	if len(c) != 1 || c[0].Kind != CandidateJoin || c[0].ReferrerID != "inviter" || c[0].Code != "" || store.rec.Fixed != nil {
		t.Fatalf("one join candidate with no invite ID, nothing fixed: %+v", store.rec)
	}
}

func TestJoinInviteHook_NothingToWrite(t *testing.T) {
	fixed := &fakeStore{rec: Record{FixedAt: t0}} // closed with no referrer
	mk := func(store Store, ports JoinPorts) facade4invitus.JoinInviteReferralHook {
		h, err := NewJoinInviteHook(config(store), ports)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	for name, tc := range map[string]struct {
		hook   facade4invitus.JoinInviteReferralHook
		invite dbo4invitus.InviteDbo
	}{
		"store not wired":       {mk(nil, joinPorts("askstage", true, nil)), joinInvite("inviter")},
		"no product":            {mk(&fakeStore{}, joinPorts("", true, nil)), joinInvite("inviter")},
		"product not in config": {mk(&fakeStore{}, joinPorts("committedme", true, nil)), joinInvite("inviter")},
		"no inviter":            {mk(&fakeStore{}, joinPorts("askstage", true, nil)), joinInvite("")},
		"own invite":            {mk(&fakeStore{}, joinPorts("askstage", true, nil)), joinInvite("newcomer")},
		"not new to product":    {mk(&fakeStore{}, joinPorts("askstage", false, nil)), joinInvite("inviter")},
		"already fixed":         {mk(fixed, joinPorts("askstage", true, nil)), joinInvite("inviter")},
	} {
		write, err := tc.hook(context.Background(), nil, tc.invite, "newcomer", t0)
		if err != nil || write != nil {
			t.Errorf("%s: want nothing, got writer=%v err=%v", name, write != nil, err)
		}
	}
	if _, err := mk(&fakeStore{}, joinPorts("askstage", true, errors.New("down")))(context.Background(), nil, joinInvite("inviter"), "newcomer", t0); err == nil {
		t.Error("a failed new-to-product check must fail")
	}
	if _, err := mk(&fakeStore{readErr: errors.New("down")}, joinPorts("askstage", true, nil))(context.Background(), nil, joinInvite("inviter"), "newcomer", t0); err == nil {
		t.Error("a failed record read must fail")
	}
}

func TestNewJoinInviteHook_RequiresPorts(t *testing.T) {
	if _, err := NewJoinInviteHook(config(nil), JoinPorts{ProductOf: joinPorts("a", true, nil).ProductOf}); err == nil {
		t.Fatal("IsNewToProduct is required")
	}
}

// The first fix point closes the record even with no valid candidate, so a
// later fix point (a second show) never attributes.
func TestFixPoint_FirstCallClosesWithoutCandidate(t *testing.T) {
	for name, codes := range map[string]ReferralCodes{
		"invalid codes count for nothing": {{Code: "bad"}},
		"no valid code":                   {codeOf("rNone", t0)},
		"no codes":                        nil,
	} {
		store := &fakeStore{}
		write, err := mustFix(store)(context.Background(), readerWith("rA"), "askstage", "creator", codes, t0)
		if err != nil || write == nil {
			t.Fatalf("%s: the first fix point must write, got %v", name, err)
		}
		if err = write(context.Background(), nil); err != nil || store.rec.FixedAt.IsZero() || store.rec.Fixed != nil {
			t.Fatalf("%s: closed with no referrer: %+v, %v", name, store.rec, err)
		}
		again, _ := mustFix(store)(context.Background(), readerWith("rA"), "askstage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
		if again != nil {
			t.Fatalf("%s: a later fix point must not attribute", name)
		}
	}
}
