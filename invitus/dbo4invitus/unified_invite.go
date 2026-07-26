package dbo4invitus

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/strongo/validation"
)

// UnifiedInviteSchemaVersion identifies the canonical Invite + InviteResponse
// model. Legacy space-joining invites remain readable while callers migrate.
const UnifiedInviteSchemaVersion = 2

// TargetType identifies what an invite is for. It deliberately contains no
// transport or client concepts.
type TargetType string

const (
	TargetTypeSpace     TargetType = "space"
	TargetTypeHappening TargetType = "happening"
	TargetTypeGame      TargetType = "game"
	TargetTypeTracker   TargetType = "tracker"
	TargetTypeUser      TargetType = "user"
)

// Target is the domain object an invitation connects a user to.
//
// Happening targets use [spaceID, happeningID]. Keeping both IDs makes
// authorization possible without loading the happening and supports indexed
// cross-invite queries.
type Target struct {
	Type TargetType `json:"type" firestore:"type"`
	IDs  []string   `json:"ids" firestore:"ids"`
}

func NewHappeningTarget(spaceID, happeningID string) Target {
	return Target{Type: TargetTypeHappening, IDs: []string{spaceID, happeningID}}
}

func (v Target) Validate() error {
	expectedIDs := 1
	switch v.Type {
	case TargetTypeSpace, TargetTypeTracker, TargetTypeUser:
	case TargetTypeHappening:
		expectedIDs = 2
	case TargetTypeGame:
		if len(v.IDs) != 1 && len(v.IDs) != 2 {
			return validation.NewErrBadRecordFieldValue("target.ids", "game target requires [gameID] or [spaceID, gameID]")
		}
		expectedIDs = len(v.IDs)
	case "":
		return validation.NewErrRecordIsMissingRequiredField("target.type")
	default:
		return validation.NewErrBadRecordFieldValue("target.type", "unsupported value: "+string(v.Type))
	}
	if len(v.IDs) != expectedIDs {
		return validation.NewErrBadRecordFieldValue(
			"target.ids",
			fmt.Sprintf("%s target requires %d ID(s), got %d", v.Type, expectedIDs, len(v.IDs)),
		)
	}
	for i, id := range v.IDs {
		if strings.TrimSpace(id) == "" {
			return validation.NewErrRecordIsMissingRequiredField(fmt.Sprintf("target.ids[%d]", i))
		}
		if strings.TrimSpace(id) != id {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("target.ids[%d]", i), "must not have surrounding whitespace")
		}
	}
	return nil
}

// SpaceID returns the space that authorizes creation of this target, if any.
func (v Target) SpaceID() string {
	switch v.Type {
	case TargetTypeSpace, TargetTypeHappening:
		if len(v.IDs) > 0 {
			return v.IDs[0]
		}
	case TargetTypeGame:
		if len(v.IDs) == 2 {
			return v.IDs[0]
		}
	}
	return ""
}

func (v Target) HappeningID() string {
	if v.Type == TargetTypeHappening && len(v.IDs) == 2 {
		return v.IDs[1]
	}
	return ""
}

// IndexKey returns a stable, delimiter-safe value for bounded target queries.
// IDs remain first-class fields on Target; this is only a denormalized index.
func (v Target) IndexKey() string {
	var key strings.Builder
	key.WriteString(string(v.Type))
	for _, id := range v.IDs {
		key.WriteByte(':')
		key.WriteString(base64.RawURLEncoding.EncodeToString([]byte(id)))
	}
	return key.String()
}

type InviteKind string

const (
	InviteKindTargeted InviteKind = "targeted"
	InviteKindOpen     InviteKind = "open"
)

func (v InviteKind) Validate() error {
	switch v {
	case InviteKindTargeted, InviteKindOpen:
		return nil
	case "":
		return validation.NewErrRecordIsMissingRequiredField("kind")
	default:
		return validation.NewErrBadRecordFieldValue("kind", "unsupported value: "+string(v))
	}
}

type InviteVisibility string

const (
	InviteVisibilityCountsOnly InviteVisibility = "counts-only"
	InviteVisibilityFirstNames InviteVisibility = "first-names"
	InviteVisibilityAvatars    InviteVisibility = "avatars"
	InviteVisibilityHidden     InviteVisibility = "hidden"
)

func (v InviteVisibility) Validate() error {
	switch v {
	case InviteVisibilityCountsOnly, InviteVisibilityFirstNames, InviteVisibilityAvatars, InviteVisibilityHidden:
		return nil
	case "":
		return validation.NewErrRecordIsMissingRequiredField("visibility")
	default:
		return validation.NewErrBadRecordFieldValue("visibility", "unsupported value: "+string(v))
	}
}

// ResponseStatus is the platform-neutral answer vocabulary shared by invite
// experiences. RSVP may add workflow semantics without owning persistence.
type ResponseStatus string

const (
	ResponseStatusYes   ResponseStatus = "yes"
	ResponseStatusMaybe ResponseStatus = "maybe"
	ResponseStatusNo    ResponseStatus = "no"
)

func (v ResponseStatus) Validate() error {
	switch v {
	case ResponseStatusYes, ResponseStatusMaybe, ResponseStatusNo:
		return nil
	case "":
		return validation.NewErrRecordIsMissingRequiredField("status")
	default:
		return validation.NewErrBadRecordFieldValue("status", "unsupported value: "+string(v))
	}
}
