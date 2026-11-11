package dbo4spaceus

import (
	"fmt"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/slice"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// BoolMetricVal record
type BoolMetricVal struct {
	Label string `json:"label,omitempty" firestore:"label,omitempty"`
	Color string `json:"color,omitempty" firestore:"color,omitempty"`
}

// BoolMetric record
type BoolMetric struct {
	True  *BoolMetricVal `json:"true,omitempty" firestore:"true,omitempty"`
	False *BoolMetricVal `json:"false,omitempty" firestore:"false,omitempty"`
}

// SpaceMetric record
type SpaceMetric struct {
	ID      string      `json:"id" firestore:"id"`
	Title   string      `json:"title" firestore:"title"`
	Mode    string      `json:"mode" firestore:"mode"` // Possible values: personal, space
	Type    string      `json:"type" firestore:"type"` // Possible values: bool, int, str
	Min     *int        `json:"min,omitempty" firestore:"min,omitempty"`
	Max     *int        `json:"max,omitempty" firestore:"max,omitempty"`
	Bool    *BoolMetric `json:"bool,omitempty" firestore:"bool,omitempty"`
	Options []string    `json:"options" firestore:"options"`
}

// Validate validates SpaceMetric record
func (v *SpaceMetric) Validate() error {
	if v.Title == "" {
		return validation.NewErrRecordIsMissingRequiredField("title")
	}
	switch v.Mode {
	case "":
		return validation.NewErrRecordIsMissingRequiredField("mode")
	case "personal", "space":
		break
	default:
		return validation.NewErrBadRecordFieldValue("mode", fmt.Sprintf("unknwon value: %s", v.Mode))
	}
	switch v.Type {
	case "":
		return validation.NewErrRecordIsMissingRequiredField("type")
	case "bool", "int", "options":
		break
	default:
		return validation.NewErrBadRecordFieldValue("type", fmt.Sprintf("unknwon value: %s", v.Type))
	}
	return nil
}

// SpaceMeetingInfo record
type SpaceMeetingInfo struct {
	ID       string     `json:"id,omitempty" firestore:"id,omitempty"`
	Stage    string     `json:"stage" firestore:"stage"`
	Started  *time.Time `json:"started,omitempty" firestore:"started,omitempty"`
	Finished *time.Time `json:"finished,omitempty" firestore:"finished,omitempty"`
}

// EarliestPossibleTime 2020-01-01
var EarliestPossibleTime = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// Validate validates record
func (v *SpaceMeetingInfo) Validate() error {
	if v.ID == "" {
		return validation.NewErrRecordIsMissingRequiredField("id")
	}
	if v.Stage == "" {
		return validation.NewErrRecordIsMissingRequiredField("stage")
	}
	if v.Finished != nil {
		if v.Finished.Before(EarliestPossibleTime) {
			return validation.NewErrBadRecordFieldValue("finished", fmt.Sprintf("Too early end date: %v", v.Finished))
		}
		if v.Started == nil {
			return validation.NewErrBadRecordFieldValue("started", "started time should be specified when finished time is presented")
		}
	}
	if v.Started != nil && v.Started.Before(EarliestPossibleTime) {
		return validation.NewErrBadRecordFieldValue("started", fmt.Sprintf("Too early start date: %v", v.Started))
	}
	return nil
}

// SpaceMeetings record
type SpaceMeetings struct {
	Retrospective *SpaceMeetingInfo `json:"retrospective,omitempty" firestore:"retrospective,omitempty"`
	Scrum         *SpaceMeetingInfo `json:"scrum,omitempty" firestore:"scrum,omitempty"`
}

// SpaceBrief is a base class for SpaceDbo
type SpaceBrief struct {
	Type      coretypes.SpaceType     `json:"type" firestore:"type"`
	GroupKind const4spaceus.GroupKind `json:"groupKind,omitempty" firestore:"groupKind,omitempty"`
	Title     string                  `json:"title" firestore:"title"`
	Status    dbmodels.Status         `json:"status" firestore:"status"`

	Modules []string `json:"modules,omitempty" firestore:"modules,omitempty"`

	with.OptionalCountryID

	// TODO: This should be populated
	ParentSpaceID string `json:"parentSpaceID,omitempty" firestore:"parentSpaceID,omitempty"`
}

func (v SpaceBrief) Validate() error {
	v.Title = strings.TrimSpace(v.Title)
	if v.Type == "" {
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	// Legacy stored values (e.g. "private", since renamed to "personal") are
	// canonicalized for the validity check so records written before a rename
	// still load. Request validation (dto4spaceus) stays strict.
	if !coretypes.IsValidSpaceType(coretypes.CanonicalSpaceType(v.Type)) {
		if v.Title == "" {
			return validation.NewErrBadRecordFieldValue("type", "unknown value")
		}
		return validation.NewErrBadRecordFieldValue("type", "unknown value for space:"+v.Title)
	}
	canonicalType := coretypes.CanonicalSpaceType(v.Type)
	if err := ValidateGroupKind(canonicalType, v.GroupKind); err != nil {
		return err
	}
	if v.Title == "" &&
		canonicalType != coretypes.SpaceTypeFamily &&
		canonicalType != coretypes.SpaceTypePersonal &&
		canonicalType != coretypes.SpaceTypeGroup {
		return fmt.Errorf("space with type %s is required to have a title", v.Type)
	}
	if v.Status == "" {
		return validation.NewErrRequestIsMissingRequiredField("status")
	} else if !IsKnownSpaceStatus(v.Status) {
		return validation.NewErrBadRecordFieldValue("status", "unknown value: "+v.Status)
	}
	if err := v.OptionalCountryID.Validate(); err != nil {
		return err
	}
	return nil
}

func ValidateGroupKind(spaceType coretypes.SpaceType, groupKind const4spaceus.GroupKind) error {
	if groupKind == "" {
		return nil
	}
	if spaceType != coretypes.SpaceTypeGroup {
		return validation.NewErrBadRecordFieldValue("groupKind", "is only valid for group spaces")
	}
	if !const4spaceus.IsKnownGroupKind(groupKind) {
		return validation.NewErrBadRecordFieldValue("groupKind", "unknown value")
	}
	return nil
}

func IsKnownSpaceStatus(status dbmodels.Status) bool {
	switch status {
	case dbmodels.StatusActive, dbmodels.StatusArchived, dbmodels.StatusDeleted, dbmodels.StatusDraft:
		return true
	}
	return false
}

const NumberOfMembersFieldName = "members"

// SpaceDbo record
type SpaceDbo struct {
	// DataAccessDecisions is server-owned. Absence means OFF at revision zero.
	DataAccessDecisions *contract4spaceus.DataAccessDecisionState `json:"dataAccessDecisions,omitempty" firestore:"dataAccessDecisions,omitempty"`
	SpaceBrief
	with.CreatedFields
	dbmodels.WithUpdatedAndVersion
	dbmodels.WithUserIDs

	//NumberOf map[string]int `json:"numberOf,omitempty" firestore:"numberOf,omitempty"`
	//
	//Contacts   []*briefs4contactus.ContactBrief `json:"contacts,omitempty" firestore:"contacts,omitempty"`

	//
	Timezone *dbmodels.Timezone `json:"timezone,omitempty" firestore:"timezone,omitempty"`
	//
	dbmodels.WithPreferredLocale
	dbmodels.WithPrimaryCurrency

	//
	Metrics []*SpaceMetric `json:"metrics,omitempty" firestore:"metrics,omitempty"`

	// PublicSlug is set once the space has claimed a public slug via
	// facade4spaceus.ClaimPublicSlug; nil (the default) means it has not.
	// Claiming one is optional and purely additive — see PublicSlugInfo.
	PublicSlug *PublicSlugInfo `json:"publicSlug,omitempty" firestore:"publicSlug,omitempty"`

	// LifecycleEpoch is a server-owned opaque canonical 128-bit epoch for the
	// root Space document. It changes only on genuine native lifecycle status
	// transitions (archive/restore), never on title or profile edits, and a
	// recreated root always gets a fresh value. Empty is allowed only on a
	// legacy record awaiting trusted native metadata-only enrollment; empty or
	// corrupt epochs must never be used as authorization evidence. Enrollment
	// of a legacy root mints fresh randomness, so re-enrollment after this
	// metadata is lost cannot reproduce an earlier admission identity.
	LifecycleEpoch string `json:"lifecycleEpoch,omitempty" firestore:"lifecycleEpoch,omitempty"`

	// LineageID is a server-owned immutable 128-bit original lineage identifier
	// for one Space incarnation. Unlike LifecycleEpoch, it is preserved across
	// active<->archived transitions and is always minted fresh when a Space is
	// created or recreated (even at a reused SpaceID). Empty is permitted only
	// on legacy records awaiting trusted native lineage enrollment.
	LineageID string `json:"lineageId,omitempty" firestore:"lineageId,omitempty"`

	// InviteGate names the product flow that alone may admit people to this
	// Space through an invite, for example "datatug.project_join". Empty (the
	// default) means ungated.
	//
	// It is set server-side by the product that creates the Space, in the
	// creating transaction (DataTug stamps its dedicated project Spaces). In
	// a gated Space, invitus stamps the gate on every personal invite it
	// mints, refuses mass invites, and its generic claim paths -- including
	// the public accept_personal_invite route -- refuse the invite with 403
	// invite_gated; only the owning product claims it, in-process, with
	// facade4invitus.AllowGate. See spec/features/invite-product-gate.
	InviteGate string `json:"inviteGate,omitempty" firestore:"inviteGate,omitempty"`

	// BootstrapMarker is the dedicated server-owned provenance marker set only
	// during trusted in-process bootstrap.
	BootstrapMarker string `json:"bootstrapMarker,omitempty" firestore:"bootstrapMarker,omitempty"`

	// CreatedByAccountContinuityID binds original Space creator ownership to the
	// creator's immutable account incarnation so a recreated account at a reused
	// UID cannot inherit original personal or legacy Space ownership.
	CreatedByAccountContinuityID string `json:"createdByAccountContinuityId,omitempty" firestore:"createdByAccountContinuityId,omitempty"`
}

//func (v *SpaceDbo) SetNumberOf(name string, value int) (update update.Update) {
//	if v.NumberOf == nil {
//		v.NumberOf = make(map[string]int)
//	}
//	v.NumberOf[name] = value
//	return update.Update{
//		Field: "numberOf." + name,
//		Value: value,
//	}
//}

// IncreaseVersion increases record version and sets timestamp
func (v *SpaceDbo) IncreaseVersion(timestamp time.Time, updatedBy string) int {
	v.Version++
	v.UpdatedAt = timestamp
	v.UpdatedBy = updatedBy
	return v.Version
}

// Validate validates record
func (v *SpaceDbo) Validate() error {
	if err := v.SpaceBrief.Validate(); err != nil {
		return err
	}
	if err := v.CreatedFields.Validate(); err != nil {
		return err
	}
	if err := v.WithUpdatedAndVersion.Validate(); err != nil {
		return err
	}
	for i, userID := range v.UserIDs {
		if strings.TrimSpace(userID) == "" {
			return validation.NewErrBadRecordFieldValue("userIDs", fmt.Errorf("empty value at index %v", i).Error())
		}
	}
	if err := v.Timezone.Validate(); err != nil {
		return fmt.Errorf("invalid 'timezone' field: %w", err)
	}
	if err := ValidateInviteGate(v.InviteGate); err != nil {
		return validation.NewErrBadRecordFieldValue("inviteGate", err.Error())
	}
	if v.LifecycleEpoch != "" {
		if err := ValidateSpaceLifecycleEpoch(v.LifecycleEpoch); err != nil {
			return validation.NewErrBadRecordFieldValue("lifecycleEpoch", err.Error())
		}
	}
	if v.LineageID != "" {
		if err := ValidateSpaceLineageID(v.LineageID); err != nil {
			return validation.NewErrBadRecordFieldValue("lineageId", err.Error())
		}
	}
	if v.CreatedByAccountContinuityID != "" {
		if !contract4spaceus.IsCanonicalAccountContinuityID(v.CreatedByAccountContinuityID) {
			return validation.NewErrBadRecordFieldValue("createdByAccountContinuityId", "must be 32 lowercase hexadecimal characters")
		}
	}
	{ // Validate "numberOf" field
		//validateCounter := func(counterName, briefsFieldName string, briefsCount int) error {
		//	if briefsCount == 0 {
		//		return nil
		//	}
		//	counter := v.NumberOf[counterName]
		//	if counter < 0 {
		//		return validation.NewErrBadRecordFieldValue("numberOf."+counterName,
		//			fmt.Sprintf("should be positive, got: %d", counter))
		//	}
		//	if briefsCount != counter {
		//		return validation.NewErrBadRecordFieldValue("numberOf."+counterName,
		//			fmt.Sprintf("%v does not match number of items in '%v' field: %v", counter, briefsFieldName, briefsCount))
		//	}
		//	return nil
		//}

		//for name, value := range v.NumberOf {
		//	if value < 0 {
		//		return validation.NewErrBadRecordFieldValue("numberOf."+name,
		//			fmt.Sprintf("should be positive, got: %d", value))
		//	}
		//}
	}

	return nil
}

// HasUser checks if space has a user with given ContactID
func (v *SpaceDbo) HasUser(uid string) bool {
	return slice.Index(v.UserIDs, uid) >= 0
}

//func NumberOfUpdateField(name string) string {
//	return "numberOf." + name
//}

//func (v *SpaceDbo) UpdateNumberOf(name string, value int) update.Update {
//	v.NumberOf[name] = value
//	return update.Update{
//		Field: NumberOfUpdateField(name),
//		Value: value,
//	}
//}
