package referral4invitus

import (
	"context"
	"errors"
	"fmt"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestAccountFirstRecordingSurvivesRefreshAndWinningRevisit(t *testing.T) {
	ctx := t.Context()
	st := &fakeStore{}
	cfg := config(st)
	eligible := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	capture, err := NewAccountCodes(cfg, eligible)
	require.NoError(t, err)
	fix, err := NewAccountFixPoint(cfg, eligible)
	require.NoError(t, err)
	db := readerWith("a", "b", "c")
	put := func(codes ReferralCodes, server time.Time, expectedWrite bool) {
		t.Helper()
		write, e := capture(ctx, db, "amastage", "buyer", codes, server)
		require.NoError(t, e)
		if expectedWrite {
			require.NotNil(t, write)
			require.NoError(t, write(ctx, nil))
		} else {
			require.Nil(t, write)
		}
	}
	a := codeOf("a", t0.AddDate(0, -6, 0))
	b := codeOf("b", t0.Add(-time.Hour))
	put(ReferralCodes{a}, t0, true)
	put(ReferralCodes{a, b}, t0.Add(time.Hour), true)
	put(ReferralCodes{a, b}, t0.Add(2*time.Hour), false)
	a.At = t0.Add(3 * time.Hour)
	put(ReferralCodes{b, a}, a.At, true)
	w, e := fix(ctx, db, "amastage", "buyer", ReferralCodes{b, a}, t0.Add(4*time.Hour))
	require.NoError(t, e)
	require.NoError(t, w(ctx, nil))
	got, fixed, e := cfg.FixedCodeRecording(ctx, db, "amastage", "buyer")
	require.NoError(t, e)
	require.Equal(t, "a", got.ReferrerID)
	require.Equal(t, t0, *got.RecordedAt)
	require.Equal(t, t0.Add(4*time.Hour), fixed)
	put(ReferralCodes{codeOf("c", t0.Add(5*time.Hour))}, t0.Add(5*time.Hour), false)
	st.rec.Fixed.RecordedAt = nil
	got, _, e = cfg.FixedCodeRecording(ctx, db, "amastage", "buyer")
	require.NoError(t, e)
	require.Empty(t, got)
}
func TestAccountRevocationAndBoundedFirstObservation(t *testing.T) {
	ctx := t.Context()
	st := &fakeStore{}
	cfg := config(st)
	ok := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	cap, _ := NewAccountCodes(cfg, ok)
	fix, _ := NewAccountFixPoint(cfg, ok)
	names := make([]string, MaxCandidates+1)
	for i := range names {
		names[i] = fmt.Sprintf("partner-%02d", i)
	}
	rd := readerWith(names...)
	for i, name := range names {
		at := t0.Add(time.Duration(i) * time.Hour)
		w, e := cap(ctx, rd, "amastage", "buyer", ReferralCodes{codeOf(name, at)}, at)
		require.NoError(t, e)
		require.NoError(t, w(ctx, nil))
	}
	require.Len(t, st.rec.Candidates, MaxCandidates)
	w, e := fix(ctx, rd, "amastage", "buyer", nil, t0.AddDate(0, 1, 0))
	require.NoError(t, e)
	require.NoError(t, w(ctx, nil))
	require.Equal(t, names[MaxCandidates], st.rec.Fixed.ReferrerID)
	require.Nil(t, st.rec.Fixed.RecordedAt)
	st.rec.FixedAt = time.Time{}
	st.rec.Fixed = nil
	rev := st.rec.Candidates[len(st.rec.Candidates)-1].Code
	original := rd.invites[rev]
	original.Status = dbo4invitus.InviteStatusRevoked
	rd.invites[rev] = original
	w, e = fix(ctx, rd, "amastage", "buyer", nil, t0.AddDate(0, 1, 0))
	require.NoError(t, e)
	require.NoError(t, w(ctx, nil))
	require.Equal(t, names[MaxCandidates-1], st.rec.Fixed.ReferrerID)
}
func TestAccountCaptureRefusesUnknownAuthority(t *testing.T) {
	ctx := t.Context()
	st := &fakeStore{}
	cfg := config(st)
	boom := errors.New("eligibility")
	denied := func(context.Context, dal.ReadSession, string, string) (bool, error) { return false, boom }
	_, err := NewAccountCodes(cfg, nil)
	require.Error(t, err)
	_, err = NewAccountFixPoint(cfg, nil)
	require.Error(t, err)
	cap, err := NewAccountCodes(cfg, denied)
	require.NoError(t, err)
	rd := readerWith("a")
	codes := ReferralCodes{codeOf("a", t0)}
	w, err := cap(ctx, rd, "amastage", "buyer", codes, t0)
	require.ErrorIs(t, err, boom)
	require.Nil(t, w)
	w, err = cap(ctx, rd, "other", "buyer", codes, t0)
	require.Error(t, err)
	require.Nil(t, w)
}

func TestAccountLateDeviceSyncDoesNotChangeWinningVisit(t *testing.T) {
	ctx := t.Context()
	st := &fakeStore{}
	cfg := config(st)
	eligible := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	cap, _ := NewAccountCodes(cfg, eligible)
	fix, _ := NewAccountFixPoint(cfg, eligible)
	rd := readerWith("earlier", "later")
	put := func(w Writer, e error) { t.Helper(); require.NoError(t, e); require.NoError(t, w(ctx, nil)) }
	put(cap(ctx, rd, "amastage", "buyer", ReferralCodes{codeOf("later", t0.Add(-time.Hour))}, t0))
	put(cap(ctx, rd, "amastage", "buyer", ReferralCodes{codeOf("earlier", t0.Add(-2*time.Hour))}, t0.Add(time.Hour)))
	put(fix(ctx, rd, "amastage", "buyer", nil, t0.Add(2*time.Hour)))
	got, _, e := cfg.FixedCodeRecording(ctx, rd, "amastage", "buyer")
	require.NoError(t, e)
	require.Equal(t, "later", got.ReferrerID)
	require.Equal(t, t0, *got.RecordedAt)
}
