package contract4invitus

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHextlersClaimStateKeepsServerEvidencePrivate(t *testing.T) {
	state := HextlersClaimState{Recipient: "test-recipient@example.com"}
	payload, err := json.Marshal(state)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(payload))
	require.Equal(t, "{private}", fmt.Sprintf("%+v", state))
	require.ErrorIs(t, json.Unmarshal([]byte(`{}`), &state), ErrHextlersClaimDenied)
}

func TestHextlersClaimAttemptHashCanonicalBinding(t *testing.T) {
	at := time.Date(2026, 12, 28, 12, 0, 0, 123456000, time.UTC)
	inv := HextlersHostingInviteIssue{Code: HextlersHostingInviteCode([24]byte{0x42}), FromUserID: "test-owner", Address: "Sam@bücher.example", Days: 37, CreatedAt: at, Expires: at.Add(time.Hour)}
	id := HextlersClaimIdentity{UID: "test-owner", Space: "personal", VerifiedEmail: "Sam@xn--bcher-kva.example", ObservedAt: at, IdentityUntil: at.Add(time.Minute)}
	window := HextlersClaimWindow{SnapshotAt: at.Add(time.Second), PaidUntil: at.AddDate(0, 0, 7), EarlierUntil: at.AddDate(0, 0, 8)}
	original, err := HextlersClaimAttemptHash(inv, id, window)
	require.NoError(t, err)
	require.Equal(t, "f4fa8cfad01b53c2395fd12ecefec81553d864d9f9664c68d04d471a26caf765", original)

	equivalent := inv
	equivalent.Address = "  Sam@XN--BCHER-KVA.EXAMPLE  "
	equivalent.CreatedAt = at.In(time.FixedZone("same instant", -3600))
	got, err := HextlersClaimAttemptHash(equivalent, id, window)
	require.NoError(t, err)
	require.Equal(t, original, got)

	anotherWindow := window
	anotherWindow.PaidUntil = time.Time{}
	got, err = HextlersClaimAttemptHash(inv, id, anotherWindow)
	require.NoError(t, err)
	require.NotEqual(t, original, got)
	anotherInvite := inv
	anotherInvite.Code = HextlersHostingInviteCode([24]byte{0x43})
	got, err = HextlersClaimAttemptHash(anotherInvite, id, window)
	require.NoError(t, err)
	require.NotEqual(t, original, got)

	for _, email := range []string{"invalid", "sam@bücher.example"} {
		changed := id
		changed.VerifiedEmail = email
		got, err := HextlersClaimAttemptHash(inv, changed, window)
		require.ErrorIs(t, err, ErrHextlersClaimDenied)
		require.Empty(t, got)
	}
}
