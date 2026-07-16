package dbo4mergeus

import "context"

// MergeRekeyer is the extension point that per-module code implements to
// participate in a user merge. When ExecuteMerge runs, it calls each registered
// MergeRekeyer in sequence (within the same transaction where possible, or in a
// subsequent idempotent chunk for cross-collection work).
//
// Privacy rule: where a field conflicts between the two users (e.g. visibility
// level or nickname preference), MergeRekeyer implementations MUST resolve to
// the most-restrictive value and document that choice in the audit comment
// returned from RekeyUser. The MergeAuditDbo.RekeyMap records every document
// rewritten; per-extension re-keying of domain records (intents, subscriptions,
// follows, UserTogethered, linkage edges) is explicitly OUT of scope for this
// package — those changes ride this interface.
//
// See SYS-ID-030 and SYS-ID-040 in the scenario catalogue for the full spec.
type MergeRekeyer interface {
	// ExtensionID returns the stable extension identifier (e.g. "togethered").
	ExtensionID() string

	// RekeyUser moves all records owned by mergedUserID to survivorUserID.
	// It must be idempotent: calling RekeyUser twice with the same arguments
	// must produce the same result without error. The returned rekeyEntries
	// map is collection→{oldID→newID} for each document rewritten; callers
	// merge these into MergeAuditDbo.RekeyMap.
	RekeyUser(ctx context.Context, survivorUserID, mergedUserID string) (rekeyEntries map[string]map[string]string, err error)
}
