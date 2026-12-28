package dbo4invitus

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHextlersStoredClaimEvidence(t *testing.T) {
	v := validHextlersHostingInvite()
	at := v.CreatedAt.Add(time.Minute)
	v.HostClaim = &HextlersClaim{
		AttemptHash: strings.Repeat("a", 64), UID: "test-recipient", Space: "test_personal",
		ObservedAt: at, IdentityUntil: at.Add(time.Hour), SnapshotAt: at,
	}
	require.NoError(t, v.Validate())
	require.Equal(t, v.HostClaim.IdentityUntil, HextlersClaimCutoff(v.Expires, v.HostClaim.IdentityUntil))
	require.Equal(t, v.Expires, HextlersClaimCutoff(v.Expires, v.Expires.Add(time.Second)))

	stored, err := json.Marshal(v)
	require.NoError(t, err)
	require.Contains(t, string(stored), `"hostClaim":{"attemptHash":`)
	var replay InviteDbo
	require.NoError(t, json.Unmarshal(stored, &replay))
	require.Equal(t, v, replay)
	require.NoError(t, replay.Validate())
	field, ok := reflect.TypeFor[InviteDbo]().FieldByName("HostClaim")
	require.True(t, ok)
	require.Equal(t, "hostClaim,omitempty", field.Tag.Get("firestore"))

	claimed := v
	claim := *v.HostClaim
	claimed.HostClaim = &claim
	claimed.Status, claimed.Claimed, claimed.ToUserID = InviteStatusAccepted, at, claim.UID
	claim.From, claim.Until = at, at.AddDate(0, 0, claimed.GrantUnits)
	require.NoError(t, claimed.Validate())

	for name, mutate := range map[string]func(*InviteDbo){
		"missing accepted receipt":                  func(v *InviteDbo) { *v = claimed; v.HostClaim = nil },
		"generic receipt":                           func(v *InviteDbo) { v.TargetType = "user"; v.Environment = "" },
		"wrong hash":                                func(v *InviteDbo) { v.HostClaim.AttemptHash = strings.ToUpper(v.HostClaim.AttemptHash) },
		"blank account":                             func(v *InviteDbo) { v.HostClaim.UID = "" },
		"blank Personal Space":                      func(v *InviteDbo) { v.HostClaim.Space = "" },
		"self grant":                                func(v *InviteDbo) { v.HostClaim.UID = v.FromUserID },
		"missing observation":                       func(v *InviteDbo) { v.HostClaim.ObservedAt = time.Time{} },
		"missing identity expiry":                   func(v *InviteDbo) { v.HostClaim.IdentityUntil = time.Time{} },
		"missing paid proof precision":              func(v *InviteDbo) { v.HostClaim.PaidUntil = at.Add(time.Nanosecond) },
		"missing previous coverage proof precision": func(v *InviteDbo) { v.HostClaim.EarlierUntil = at.Add(time.Nanosecond) },
		"missing snapshot":                          func(v *InviteDbo) { v.HostClaim.SnapshotAt = time.Time{} },
		"snapshot before observation":               func(v *InviteDbo) { v.HostClaim.SnapshotAt = at.Add(-time.Second) },
		"snapshot at cutoff":                        func(v *InviteDbo) { v.HostClaim.SnapshotAt = v.HostClaim.IdentityUntil },
		"unrepresentable interval":                  func(v *InviteDbo) { v.HostClaim.PaidUntil = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC) },
		"pending with dates":                        func(v *InviteDbo) { v.HostClaim.From = at },
		"revoked with unresolved claim":             func(v *InviteDbo) { v.Status = InviteStatusRevoked; v.Revoked = at },
		"accepted by wrong user":                    func(v *InviteDbo) { *v = claimed; v.ToUserID = "other" },
		"accepted after observation expired":        func(v *InviteDbo) { *v = claimed; v.Claimed = v.HostClaim.IdentityUntil },
		"accepted with mismatched dates": func(v *InviteDbo) {
			*v = claimed
			changed := *claimed.HostClaim
			changed.Until = at.Add(time.Hour)
			v.HostClaim = &changed
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := v
			claim := *v.HostClaim
			bad.HostClaim = &claim
			mutate(&bad)
			require.Error(t, bad.Validate())
		})
	}
}
