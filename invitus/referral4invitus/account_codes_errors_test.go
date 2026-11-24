package referral4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/stretchr/testify/require"
)

func TestAccountCodes_ErrorPaths(t *testing.T) {
	ctx := t.Context()
	yes := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	no := func(context.Context, dal.ReadSession, string, string) (bool, error) { return false, nil }
	_, err := NewAccountCodes(Config{}, yes)
	require.Error(t, err, "invalid config")

	boom := errors.New("boom")
	codes := ReferralCodes{codeOf("a", t0)}
	run := func(st *fakeStore, eligible FixPointEligibility, rd *fakeReader, uid string, list ReferralCodes, now time.Time) (Writer, error) {
		capture, e := NewAccountCodes(config(st), eligible)
		require.NoError(t, e)
		return capture(ctx, rd, "qnastage", uid, list, now)
	}
	_, err = run(&fakeStore{}, yes, readerWith("a"), "", codes, t0)
	require.Error(t, err, "no user")
	_, err = run(&fakeStore{}, yes, readerWith("a"), "buyer", ReferralCodes{{Code: "bad", At: t0}}, t0)
	require.Error(t, err, "invalid codes")
	w, err := run(&fakeStore{}, yes, readerWith("a"), "buyer", nil, t0)
	require.NoError(t, err)
	require.Nil(t, w, "no codes, no write")
	_, err = run(&fakeStore{readErr: boom}, yes, readerWith("a"), "buyer", codes, t0)
	require.ErrorIs(t, err, boom)
	w, err = run(&fakeStore{rec: Record{FixedAt: t0}}, yes, readerWith("a"), "buyer", codes, t0)
	require.NoError(t, err)
	require.Nil(t, w, "a fixed record is closed")
	_, err = run(&fakeStore{rec: Record{Candidates: []Candidate{{Kind: "x"}}}}, yes, readerWith("a"), "buyer", codes, t0)
	require.Error(t, err, "invalid stored record")
	_, err = run(&fakeStore{}, no, readerWith("a"), "buyer", codes, t0)
	require.ErrorContains(t, err, "unconfirmed")
	_, err = run(&fakeStore{}, yes, &fakeReader{err: boom}, "buyer", codes, t0)
	require.ErrorIs(t, err, boom)
}

func TestFixedCodeRecording_ErrorPaths(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")
	_, _, err := config(nil).FixedCodeRecording(ctx, readerWith(), "qnastage", "buyer")
	require.Error(t, err, "no store")
	_, _, err = config(&fakeStore{readErr: boom}).FixedCodeRecording(ctx, readerWith(), "qnastage", "buyer")
	require.ErrorIs(t, err, boom)
	_, _, err = config(&fakeStore{rec: Record{Candidates: []Candidate{{Kind: "x"}}}}).FixedCodeRecording(ctx, readerWith(), "qnastage", "buyer")
	require.Error(t, err, "invalid record")

	// A fixed code that is not among the recorded candidates gives no date.
	recorded := t0
	fixed := Candidate{Kind: CandidateReferral, Code: codeOf("a", t0).Code, ReferrerID: "a", At: t0, RecordedAt: &recorded}
	st := &fakeStore{rec: Record{FixedAt: t0.Add(time.Hour), Fixed: &fixed}}
	got, _, err := config(st).FixedCodeRecording(ctx, readerWith(), "qnastage", "buyer")
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestAccountFixPoint_StillEligibleReadError(t *testing.T) {
	ctx := t.Context()
	yes := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	recorded := t0
	st := &fakeStore{rec: Record{Candidates: []Candidate{{Kind: CandidateReferral, Code: codeOf("a", t0).Code, ReferrerID: "a", At: t0, RecordedAt: &recorded}}}}
	fix, err := NewAccountFixPoint(config(st), yes)
	require.NoError(t, err)
	boom := errors.New("boom")
	_, err = fix(ctx, &fakeReader{err: boom}, "qnastage", "buyer", nil, t0.Add(time.Hour))
	require.ErrorIs(t, err, boom)
}
