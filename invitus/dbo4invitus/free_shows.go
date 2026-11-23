package dbo4invitus

import (
	"regexp"
	"strings"

	"github.com/strongo/validation"
)

// AMAStage free-show codes (storage F1, approved 2026-11-20; the band added
// by the founder's ruling "Admin picks the band"): a platform admin's
// one-claim, product-owned, PIN-less, spaceless mass invite that grants
// GrantUnits free shows at GrantBand to one email or one channel's verified
// owner.
const (
	// TargetTypeAMAStageFreeShows is a free-show code.
	// TargetIDs = [adminUserID, target], target is "email:<lower-cased email>"
	// or "<platform>:<channel ID>" (youtube, twitch).
	TargetTypeAMAStageFreeShows = "amastage_free_shows"
	// FreeShowsIDLength is a free-show code's ID length, [A-Z2-9].
	FreeShowsIDLength = 10
	// MaxGrantUnits bounds a free-show code's shows.
	MaxGrantUnits = 5
)

// Free-show target kinds (the prefix of TargetIDs[1]).
const (
	FreeShowsTargetEmail   = "email"
	FreeShowsTargetYouTube = "youtube"
	FreeShowsTargetTwitch  = "twitch"
)

var (
	freeShowsIDPattern = regexp.MustCompile(`^[A-Z2-9]{10}$`)
	grantBandPattern   = regexp.MustCompile(`^[0-5]$`)
	channelIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// IsFreeShowsID reports whether id has the shape of a free-show code ID.
func IsFreeShowsID(id string) bool { return freeShowsIDPattern.MatchString(id) }

// IsGrantBand reports whether band is an audience band "0".."5".
func IsGrantBand(band string) bool { return grantBandPattern.MatchString(band) }

// FreeShowsTarget is a free-show code's target, parsed from TargetIDs[1].
type FreeShowsTarget struct {
	Kind      string // FreeShowsTargetEmail, FreeShowsTargetYouTube or FreeShowsTargetTwitch
	Email     string // for an email target, lower-cased
	ChannelID string // for a channel target
}

// String is the target as stored in TargetIDs[1].
func (t FreeShowsTarget) String() string {
	if t.Kind == FreeShowsTargetEmail {
		return t.Kind + ":" + t.Email
	}
	return t.Kind + ":" + t.ChannelID
}

// ParseFreeShowsTarget parses a stored target; ok is false for any other shape.
func ParseFreeShowsTarget(s string) (FreeShowsTarget, bool) {
	kind, value, found := strings.Cut(s, ":")
	if !found {
		return FreeShowsTarget{}, false
	}
	switch kind {
	case FreeShowsTargetEmail:
		at := strings.IndexByte(value, '@')
		if at < 1 || strings.Count(value, "@") != 1 || at == len(value)-1 || value != strings.ToLower(value) || strings.ContainsAny(value, " \t\r\n") || len(value) > 254 {
			return FreeShowsTarget{}, false
		}
		return FreeShowsTarget{Kind: kind, Email: value}, true
	case FreeShowsTargetYouTube, FreeShowsTargetTwitch:
		if !channelIDPattern.MatchString(value) {
			return FreeShowsTarget{}, false
		}
		return FreeShowsTarget{Kind: kind, ChannelID: value}, true
	}
	return FreeShowsTarget{}, false
}

// validateFreeShows checks a free-show code: a PIN-less, spaceless mass
// invite naming its admin first and its target second, single claim, with
// an expiry, 1..MaxGrantUnits shows at one band, and no discount fields.
func (v InviteDbo) validateFreeShows() error {
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("type", "a free-show code must be a mass invite")
	}
	if v.Pin != "" {
		return validation.NewErrBadRecordFieldValue("pin", "a free-show code must not have a PIN")
	}
	if len(v.TargetIDs) != 2 || v.TargetIDs[0] != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a free-show code's target IDs are [adminUserID, target]")
	}
	if _, ok := ParseFreeShowsTarget(v.TargetIDs[1]); !ok {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a free-show code's target is email:<email>, youtube:<channel ID> or twitch:<channel ID>")
	}
	if v.SpaceID != "" || len(v.Roles) > 0 || v.MemberRole != "" {
		return validation.NewErrBadRecordFieldValue("spaceID", "a free-show code is spaceless and grants no role")
	}
	if v.Limit != 1 {
		return validation.NewErrBadRecordFieldValue("limit", "a free-show code is single use (limit 1)")
	}
	if v.Expires.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("expires")
	}
	if v.GrantUnits < 1 || v.GrantUnits > MaxGrantUnits {
		return validation.NewErrBadRecordFieldValue("grantUnits", "a free-show code grants 1 to 5 shows")
	}
	if !IsGrantBand(v.GrantBand) {
		return validation.NewErrBadRecordFieldValue("grantBand", "an audience band 0 to 5")
	}
	if v.DiscountClaim != nil || v.ReservedCount != 0 {
		return validation.NewErrBadRecordFieldValue("discountClaim", "a free-show code carries no discount claim")
	}
	switch v.Status {
	case InviteStatusAccepted:
		if len(v.AcceptedByUserIDs) != 1 || v.AcceptedByUserIDs[0] == "" || v.AcceptedCount != 1 || v.Claimed.IsZero() || !v.Revoked.IsZero() {
			return validation.NewErrBadRecordFieldValue("status", "an accepted free-show code has exactly one claimant, a claim time and no revocation")
		}
		if !v.Claimed.Before(v.Expires) {
			return validation.NewErrBadRecordFieldValue("claimed", "a free-show code is claimed before it expires")
		}
	case InviteStatusPending, InviteStatusRevoked:
		if len(v.AcceptedByUserIDs) != 0 || v.AcceptedCount != 0 || !v.Claimed.IsZero() {
			return validation.NewErrBadRecordFieldValue("status", "an unclaimed free-show code has no claimant")
		}
		if (v.Status == InviteStatusRevoked) == v.Revoked.IsZero() {
			return validation.NewErrBadRecordFieldValue("revoked", "a free-show code has a revocation time exactly when it is revoked")
		}
	default:
		return validation.NewErrBadRecordFieldValue("status", "a free-show code is pending, accepted or revoked")
	}
	return nil
}
