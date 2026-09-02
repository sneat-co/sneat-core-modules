// Package const4windowus holds the identifiers of the windowus module: the
// scoped, non-member access grant an organisation Space gives to one person
// about one other person (see backstage/WINDOW-MODEL.md).
package const4windowus

import "github.com/sneat-co/sneat-go-core/coretypes"

// ExtensionID is the per-space module id, so every windowus document lives
// under spaces/{spaceID}/ext/windows/.
//
// It deliberately does NOT match this Go package family's name (windowus).
// The storage path was ratified by the founder on 2026-09-02 as
// spaces/{S}/ext/windows/windows/{windowID} (WINDOW-MODEL.md §3), and a
// storage path is far more expensive to change than a package name.
const ExtensionID coretypes.ExtID = "windows"

// WindowsCollection holds the AUTHORITATIVE window records, in the HOST Space.
// A window holder is never a member of the host Space and must never be able
// to read one of these; see dbo4windowus.WindowDbo's read-gate invariant.
const WindowsCollection = "windows"

// GrantsCollection holds the home-Space MIRROR of a window, in the HOLDER's own
// Space. Its last path segment is deliberately NOT "windows": mirrors and host
// records must not share a Firestore collection group, or an index declared for
// one would silently cover the other and a query meant for one would match the
// other.
const GrantsCollection = "grants"

// SubjectsCollection holds per-subject host-side state -- the seat the
// `restricted` safeguarding lock fills.
//
// Documents here are addressed by an UNGUESSABLE id with subjectContactID as an
// ordinary indexed field, never by the bare contact id. A document's own
// existence at a derivable path is a disclosure in its own right, and "does
// this child carry a safeguarding lock?" is precisely the disclosure the
// window model exists to prevent.
const SubjectsCollection = "subjects"

// SpaceLinkRoleWindowHost and SpaceLinkRoleWindowHome are the ONE directed role
// pair windowus owns on a linkage Space-to-Space edge: the host organisation
// Space on the source end, the holder's home Space on the target end.
//
// A linkage edge stores role SETS rather than pair instances, so exactly one
// directed pair per edge is representable. Naming windowus's pair here, and
// refusing anything else in the authorizer, keeps a window proof from
// authorizing another module's edge semantics.
const (
	SpaceLinkRoleWindowHost = "windowHost"
	SpaceLinkRoleWindowHome = "windowHome"
)
