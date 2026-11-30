// Package inbox4notificator implements the in-app inbox delivery channel of the
// notifications-convergence design (§2.4 delivery / §2.6 space-vs-user): a thin
// Firestore-backed store of "inbox item" documents that the in-app channel
// (channels4notificator.InAppSender) writes, and that a future frontend inbox
// surface (bell + list + mark-read) reads live.
//
// Dual path (design decision 5, resolved 2026-07-03):
//   - space-scoped notifications land under /spaces/{spaceID}/notifications/{id}
//   - user-level notifications land under /users/{userID}/notifications/{id}
//
// {id} is the same Extension.SubjectKind.SubjectID.EventID dedup key the
// notificator engine already uses, so re-delivery of the same business event
// updates (Set) the same inbox doc instead of duplicating it — naturally
// idempotent.
package inbox4notificator

import (
	"strings"
	"time"

	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// NotificationsCollection is the sub-collection name for in-app inbox documents
// under BOTH /spaces/{spaceID}/notifications and /users/{userID}/notifications
// (design §2.4/§2.6). The parent (a space or a user doc) decides the path; the
// leaf collection name is the same for both.
const NotificationsCollection = "notifications"

// InboxItem is one in-app inbox notification document — a thin, boring v1 that
// carries just enough to (a) dedup/idempotently write it, (b) render a list row
// and a deep-link on the frontend, and (c) track read/unread state.
//
// Recipient scope is EXACTLY ONE of UserID (user-level) or SpaceID (space-scoped),
// mirroring facade4notificator.Notification's user-xor-space rule. That single set
// field is also what routes the document to the correct dual path (see store.go).
type InboxItem struct {
	// --- source notification identity (the dedup key parts, design §2.1) -----
	// Together these form the doc id via DocID(), so a retry updates one doc.
	Extension   string `json:"extension" firestore:"extension"`
	SubjectKind string `json:"subjectKind" firestore:"subjectKind"`
	SubjectID   string `json:"subjectID" firestore:"subjectID"`
	EventID     string `json:"eventID" firestore:"eventID"`

	// --- recipient scope (exactly one set) -----------------------------------
	UserID  string `json:"userID,omitempty" firestore:"userID,omitempty"`
	SpaceID string `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`

	// --- rendered content for the list row (from RenderedMessage) ------------
	// Title is optional (RenderedMessage.Subject); Body is the message text.
	Title string `json:"title,omitempty" firestore:"title,omitempty"`
	Body  string `json:"body" firestore:"body"`

	// --- read/unread state ---------------------------------------------------
	IsRead bool      `json:"isRead,omitempty" firestore:"isRead,omitempty"`
	ReadAt time.Time `json:"readAt,omitempty" firestore:"readAt,omitempty"`

	// CreatedAt is when the inbox item was first written (design list ordering).
	with.CreatedAtField
}

// DocID returns the Firestore-doc-ID-safe dedup identity of this item:
// "extension.subjectKind.subjectID.eventID" — the same tuple the notificator
// engine keys events by (extensions4notificator.UserNotificationArgs.String()).
// Any '/' in a part is replaced with '_' since a Firestore doc ID may not
// contain a slash; the four parts are otherwise dot-joined verbatim.
func (v InboxItem) DocID() string {
	return DocID(v.Extension, v.SubjectKind, v.SubjectID, v.EventID)
}

// DocID builds the dedup doc id from the four identity parts. Exported so the
// in-app sender and the frontend can compute the same id independently.
func DocID(extension, subjectKind, subjectID, eventID string) string {
	safe := func(s string) string { return strings.ReplaceAll(s, "/", "_") }
	return safe(extension) + "." + safe(subjectKind) + "." + safe(subjectID) + "." + safe(eventID)
}

// Validate satisfies the dalgo record data contract. It enforces the required
// source-identity fields, a non-empty Body, and the user-xor-space recipient
// rule (mirroring Notification.Validate).
func (v *InboxItem) Validate() error {
	if v.Extension == "" {
		return validation.NewErrRecordIsMissingRequiredField("extension")
	}
	if v.SubjectKind == "" {
		return validation.NewErrRecordIsMissingRequiredField("subjectKind")
	}
	if v.SubjectID == "" {
		return validation.NewErrRecordIsMissingRequiredField("subjectID")
	}
	if v.EventID == "" {
		return validation.NewErrRecordIsMissingRequiredField("eventID")
	}
	if v.Body == "" {
		return validation.NewErrRecordIsMissingRequiredField("body")
	}
	if v.UserID == "" && v.SpaceID == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID|spaceID")
	}
	if v.UserID != "" && v.SpaceID != "" {
		return validation.NewErrBadRecordFieldValue("userID", "userID and spaceID are mutually exclusive")
	}
	return v.CreatedAtField.Validate()
}
