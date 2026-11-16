package referral4invitus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
)

// The hook must satisfy the auth module's hook type exactly.
var _ facade4auth.RegistrationReferralHook = Hook(nil)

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

func codeOf(referrerID string, at time.Time, source string) dto4userus.ReferralCode {
	return dto4userus.ReferralCode{Code: InviteID(testKey, "askstage", referrerID), Source: source, At: at}
}

func readerWith(referrers ...string) *fakeReader {
	f := &fakeReader{invites: map[string]dbo4invitus.InviteDbo{}}
	for _, r := range referrers {
		f.invites[InviteID(testKey, "askstage", r)] = referral("askstage", r)
	}
	return f
}

func TestInviteID_StableReservedFormatAndKeyed(t *testing.T) {
	a := InviteID(testKey, "askstage", "u1")
	if a != InviteID(testKey, "askstage", "u1") {
		t.Fatal("the same inputs must give the same ID")
	}
	if err := (dto4userus.ReferralCode{Code: a, At: t0}).Validate(); err != nil {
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

func TestCredit_LastValidCodeWinsAndAllCodesKept(t *testing.T) {
	f := readerWith("rA", "rB")
	codes := dto4userus.ReferralCodes{codeOf("rA", t0, "x"), codeOf("rB", t0.Add(time.Hour), "whatsapp")}
	got, err := Credit(context.Background(), f, testKey, "askstage", "visitor", codes, t0)
	if err != nil || got == nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got.ReferrerID != "rB" || got.Source != "whatsapp" || got.Code != codes[1].Code || got.ProductID != "askstage" || !got.At.Equal(codes[1].At) {
		t.Errorf("the last code must win: %+v", got)
	}
	if len(got.Codes) != 2 || got.Codes[0].Code != codes[0].Code {
		t.Errorf("all codes must be kept: %+v", got.Codes)
	}
	if f.reads != 2 {
		t.Errorf("one read per code, got %d", f.reads)
	}
}

func TestCredit_SameTimeLaterInListWins_EarlierTimeLoses(t *testing.T) {
	f := readerWith("rA", "rB", "rC")
	codes := dto4userus.ReferralCodes{codeOf("rA", t0, ""), codeOf("rB", t0, ""), codeOf("rC", t0.Add(-time.Hour), "")}
	got, _ := Credit(context.Background(), f, testKey, "askstage", "visitor", codes, t0)
	if got == nil || got.ReferrerID != "rB" {
		t.Fatalf("want rB, got %+v", got)
	}
}

func TestCredit_SkipsInvalidCodes(t *testing.T) {
	now := t0
	f := readerWith("rA")
	add := func(referrer string, mutate func(*dbo4invitus.InviteDbo)) dto4userus.ReferralCode {
		inv := referral("askstage", referrer)
		mutate(&inv)
		id := InviteID(testKey, "askstage", referrer)
		f.invites[id] = inv
		return dto4userus.ReferralCode{Code: id, At: now}
	}
	forged := referral("askstage", "rF")
	f.invites["mi_"+strings.Repeat("f", 32)] = forged
	codes := dto4userus.ReferralCodes{
		{Code: "mi_" + strings.Repeat("n", 32), At: now}, // not found
		{Code: "mi_" + strings.Repeat("f", 32), At: now}, // ID is not the MAC of its targets
		add("visitor", func(*dbo4invitus.InviteDbo) {}),  // own code
		add("rRev", func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked }),
		add("rExp", func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusExpired }),
		add("rOld", func(v *dbo4invitus.InviteDbo) { v.Expires = now }),
		add("rPers", func(v *dbo4invitus.InviteDbo) { v.Type = dbo4invitus.InviteTypePersonal }),
		add("rCM", func(v *dbo4invitus.InviteDbo) { v.TargetType = dbo4invitus.TargetTypeCMReferral }),
		add("rShort", func(v *dbo4invitus.InviteDbo) { v.TargetIDs = v.TargetIDs[:1] }),
		add("rOther", func(v *dbo4invitus.InviteDbo) { v.TargetIDs[0] = "committedme" }),
	}
	got, err := Credit(context.Background(), f, testKey, "askstage", "visitor", codes, now)
	if err != nil || got != nil {
		t.Fatalf("every code is invalid: got %+v, %v", got, err)
	}
	live := add("rLive", func(v *dbo4invitus.InviteDbo) { v.Expires = now.Add(time.Hour) })
	got, _ = Credit(context.Background(), f, testKey, "askstage", "visitor", append(codes, live), now)
	if got == nil || got.ReferrerID != "rLive" {
		t.Fatalf("a code that expires later is valid: %+v", got)
	}
}

func TestCredit_ReadFailureIsAnError(t *testing.T) {
	f := &fakeReader{err: errors.New("unavailable")}
	if _, err := Credit(context.Background(), f, testKey, "askstage", "visitor", dto4userus.ReferralCodes{codeOf("rA", t0, "")}, t0); err == nil {
		t.Fatal("a failed read must be reported")
	}
}

type fakeStore struct {
	userID string
	got    Attribution
	err    error
}

func (s *fakeStore) WriteAttributionTx(_ context.Context, _ dal.ReadwriteTransaction, userID string, a Attribution) error {
	s.userID, s.got = userID, a
	return s.err
}

func askstageConfig(store Store) Config {
	return Config{IDKey: testKey, Programs: []Program{{ProductID: "askstage", AppID: "askstage"}}, Store: store, Now: func() time.Time { return t0 }}
}

func TestNewRegistrationHook_WritesThroughStore(t *testing.T) {
	store := &fakeStore{}
	hook, err := NewRegistrationHook(askstageConfig(store))
	if err != nil {
		t.Fatal(err)
	}
	write, err := hook(context.Background(), readerWith("rA"), "visitor", "askstage", dto4userus.ReferralCodes{codeOf("rA", t0, "x")})
	if err != nil || write == nil {
		t.Fatalf("want a writer, got %v", err)
	}
	if err = write(context.Background(), nil); err != nil || store.userID != "visitor" || store.got.ReferrerID != "rA" {
		t.Fatalf("store got %q %+v, %v", store.userID, store.got, err)
	}
}

func TestNewRegistrationHook_NothingToWrite(t *testing.T) {
	unwired, _ := NewRegistrationHook(askstageConfig(nil))
	wired, _ := NewRegistrationHook(askstageConfig(&fakeStore{}))
	valid := dto4userus.ReferralCodes{codeOf("rA", t0, "")}
	for name, tc := range map[string]struct {
		hook  Hook
		app   string
		codes dto4userus.ReferralCodes
	}{
		"store not wired (owner has not approved the fields)": {unwired, "askstage", valid},
		"app not in a program":                                {wired, "datatug", valid},
		"invalid codes":                                       {wired, "askstage", dto4userus.ReferralCodes{{Code: "bad"}}},
		"no valid code":                                       {wired, "askstage", dto4userus.ReferralCodes{codeOf("rNone", t0, "")}},
	} {
		write, err := tc.hook(context.Background(), readerWith("rA"), "visitor", tc.app, tc.codes)
		if err != nil || write != nil {
			t.Errorf("%s: want nothing to write, got writer=%v err=%v", name, write != nil, err)
		}
	}
	if _, err := wired(context.Background(), &fakeReader{err: errors.New("down")}, "visitor", "askstage", valid); err == nil {
		t.Error("a failed read must fail the hook")
	}
}

func TestNewRegistrationHook_DefaultsClock(t *testing.T) {
	cfg := askstageConfig(&fakeStore{})
	cfg.Now = nil
	hook, err := NewRegistrationHook(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if write, _ := hook(context.Background(), readerWith("rA"), "visitor", "askstage", dto4userus.ReferralCodes{codeOf("rA", t0, "")}); write == nil {
		t.Fatal("the default clock must accept a non-expiring code")
	}
}

func TestConfig_Validate(t *testing.T) {
	ok := askstageConfig(nil)
	for name, tc := range map[string]struct {
		cfg   Config
		field string
	}{
		"short key":   {Config{IDKey: []byte("short"), Programs: ok.Programs}, "key"},
		"no programs": {Config{IDKey: testKey}, "program"},
		"bad product": {Config{IDKey: testKey, Programs: []Program{{ProductID: "Ask Stage", AppID: "askstage"}}}, "productID"},
		"unknown app": {Config{IDKey: testKey, Programs: []Program{{ProductID: "askstage", AppID: "nope"}}}, "registration app"},
		"duplicate":   {Config{IDKey: testKey, Programs: []Program{{"askstage", "askstage"}, {"askstage2", "askstage"}}}, "twice"},
	} {
		_, err := NewRegistrationHook(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: want an error naming %q, got %v", name, tc.field, err)
		}
	}
}
