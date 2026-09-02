package dto4spaceus

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSpaceRequestValidateRejectsWhatNewSpaceKeyPanicsOn closes a
// validate/panic hole found by the budgetus stream.
//
// SpaceRequest.Validate() used to reject only an EMPTY spaceID, but every
// consumer eventually hands the same value to coretypes.NewSpaceKey, which
// PANICS on anything outside its allowed charset:
//
//	func NewSpaceKey(spaceID SpaceID) *record.Key {
//	    if err := ValidateSpaceID(spaceID); err != nil {
//	        panic(err.Error())
//	    }
//	    ...
//	}
//
// So a request body carrying a perfectly ordinary-looking "my-space" produced
// a PANIC -- a 500 and an on-call page -- where the honest answer is a 400.
// Every extension that decodes a body embedding SpaceRequest inherited the
// hole (budgetus defended locally; gametable hit the path-segment variant).
//
// coretypes.ValidateSpaceID is the non-panicking form of exactly the same
// rule, and its own doc comment says "Request DTOs must call this before
// passing untrusted IDs to NewSpaceKey". This test pins that Validate() now
// does.
func TestSpaceRequestValidateRejectsWhatNewSpaceKeyPanicsOn(t *testing.T) {
	rejected := []struct {
		name    string
		spaceID coretypes.SpaceID
	}{
		{"empty", ""},
		{"whitespace only", "   "},
		{"hyphen (the budgetus report)", "my-space"},
		{"path segment", "spaces/abc"},
		{"parent traversal", "../etc"},
		{"leading slash", "/abc"},
		{"dot", "my.space"},
		{"space char", "my space"},
		{"emoji", "space\U0001F600"},
		{"at sign", "a@b"},
		{"tilde without spot prefix", "~abc"},
		{"spot prefix with empty suffix", "spot~"},
		{"too long", coretypes.SpaceID(strings.Repeat("a", 31))},
	}

	for _, tt := range rejected {
		t.Run("rejected/"+tt.name, func(t *testing.T) {
			request := SpaceRequest{SpaceID: tt.spaceID}

			// The invariant that matters: Validate returns an error and the
			// value NEVER reaches NewSpaceKey to panic there.
			err := request.Validate()
			require.Error(t, err, "Validate() must reject %q rather than let NewSpaceKey panic on it", tt.spaceID)

			// And prove the premise: this really is a value NewSpaceKey panics on.
			assert.Panics(t, func() { _ = coretypes.NewSpaceKey(tt.spaceID) },
				"precondition: NewSpaceKey is expected to panic on %q", tt.spaceID)
		})
	}

	accepted := []struct {
		name    string
		spaceID coretypes.SpaceID
	}{
		{"lowercase alphanumeric", "abc123"},
		{"underscore", "my_space"},
		{"digits only", "123"},
		{"spot space (reserved separator)", "spot~abc123"},
		{"max length", coretypes.SpaceID(strings.Repeat("a", 30))},

		// These three look like they ought to be rejected, and coretypes'
		// own error string even claims it rejects "uppercase letters" -- but
		// ValidateSpaceID delegates to core.IsAlphanumericOrUnderscore, which
		// is built on unicode.IsLetter and therefore accepts BOTH uppercase
		// and non-Latin letters. NewSpaceKey does not panic on them, so this
		// DTO must not reject them either: the contract being pinned here is
		// "Validate rejects exactly what NewSpaceKey panics on", no more.
		// Tightening the charset is a sneat-go-core decision, deliberately not
		// taken here. (The misleading error text is reported, not patched.)
		{"uppercase (accepted by unicode.IsLetter)", "MySpace"},
		{"mixed case (accepted by unicode.IsLetter)", "mySpace"},
		{"non-latin letters (accepted by unicode.IsLetter)", "простір"},
	}

	for _, tt := range accepted {
		t.Run("accepted/"+tt.name, func(t *testing.T) {
			request := SpaceRequest{SpaceID: tt.spaceID}
			require.NoError(t, request.Validate(), "Validate() must accept %q", tt.spaceID)
			assert.NotPanics(t, func() { _ = coretypes.NewSpaceKey(tt.spaceID) },
				"a value Validate() accepts must never panic NewSpaceKey")
		})
	}
}

// TestSiblingRequestsValidateSpaceID covers the request DTOs in this package
// that carry their OWN SpaceID field instead of embedding SpaceRequest, and so
// did not inherit the fix above. They reach the same NewSpaceKey.
func TestSiblingRequestsValidateSpaceID(t *testing.T) {
	const bad = coretypes.SpaceID("my-space")

	t.Run("CreateChildSpaceRequest", func(t *testing.T) {
		request := CreateChildSpaceRequest{SpaceID: bad, Title: "Girls U14"}
		require.Error(t, request.Validate(), "must reject a spaceID NewSpaceKey panics on")

		request.SpaceID = "club1"
		require.NoError(t, request.Validate())
	})

	t.Run("ListChildSpacesRequest", func(t *testing.T) {
		request := ListChildSpacesRequest{SpaceID: bad}
		require.Error(t, request.Validate(), "must reject a spaceID NewSpaceKey panics on")

		request.SpaceID = "club1"
		require.NoError(t, request.Validate())
	})
}
