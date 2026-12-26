package dbo4userus

import (
	"fmt"
	"maps"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/bots-go-framework/bots-fw-store/botsfwmodels"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/core/coremodels"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

type WithUserIDs struct {
	UserIDs map[string]string `json:"userIDs,omitempty" firestore:"userIDs,omitempty"`
}

func (v *WithUserIDs) SetUserID(spaceID coretypes.SpaceID, userID string) {
	if v.UserIDs == nil {
		v.UserIDs = map[string]string{string(spaceID): userID}
	} else {
		v.UserIDs[string(spaceID)] = userID
	}
}

var _ botsfwmodels.AppUserData = (*UserDbo)(nil)
var _ botsfwmodels.AppUserData = (*userBotsFwAdapter)(nil)

// UserDbo is a record that holds information about user
type UserDbo struct {
	briefs4contactus.ContactBase
	with.CreatedFields
	dbmodels.WithPreferredLocale
	dbmodels.WithPrimaryCurrency
	dbmodels.WithLastCurrencies
	botsfwmodels.WithBotUserIDs
	coremodels.SmsStats

	appuser.AccountsOfUser
	appuser.WithLastLogin

	//dbo4linkage.WithRelatedAndIDs

	InvitedByUserID string `firestore:"invitedByUserID,omitempty" ` // TODO: Prevent circular references! see users 6032980589936640 & 5998019824582656

	// MergedIntoUserID is a forward pointer set when this user record is
	// tombstoned by an account merge (SYS-ID-030): the losing AppUser keeps
	// this reference to the surviving AppUser so late-arriving webhooks and
	// stale channel identities resolve through it. A non-empty value means
	// the record is a tombstone and must not be treated as an active user.
	MergedIntoUserID string `json:"mergedIntoUserID,omitempty" firestore:"mergedIntoUserID,omitempty"`

	IsAnonymous bool `json:"isAnonymous" firestore:"isAnonymous"` // Intentionally do not omitempty
	//Title string

	Defaults *UserDefaults `json:"defaults,omitempty" firestore:"defaults,omitempty"`

	Email         string `json:"email,omitempty"  firestore:"email,omitempty"`
	EmailVerified bool   `json:"emailVerified"  firestore:"emailVerified"`

	dbmodels.WithTimezone
	with.EmailsField
	with.PhonesField

	// List of spaces a user belongs to
	Spaces map[string]*UserSpaceBrief `json:"spaces,omitempty"   firestore:"spaces,omitempty"`

	SpaceIDs       []string `json:"spaceIDs,omitempty" firestore:"spaceIDs,omitempty"`
	DefaultSpaceID string   `json:"defaultSpaceRef" firestore:"defaultSpaceRef"`

	Created dbmodels.CreatedInfo `json:"created" firestore:"created"`

	//models4debtus.WithGroups

	// TODO: Should this be moved to company members?
	//models.DatatugUser

	ReferredBy string `firestore:"referredBy,omitempty"`

	LastFeedbackAt   time.Time `firestore:"lastFeedbackAt,omitempty"`
	LastFeedbackRate string    `firestore:"lastFeedbackRate,omitempty"`
}

func (v *UserDbo) GetFullName() string {
	return v.Names.GetFullName()
}

// SetSpaceBrief sets space brief and adds spaceID to the list of space IDs if needed
func (v *UserDbo) SetSpaceBrief(spaceID coretypes.SpaceID, brief *UserSpaceBrief) (updates []update.Update) {
	if spaceID == "" {
		panic("spaceID is empty string")
	}
	if brief == nil {
		panic("brief is nil")
	}
	if v.Spaces == nil {
		v.Spaces = make(map[string]*UserSpaceBrief, 1)
	}
	v.Spaces[string(spaceID)] = brief
	updates = append(updates, update.ByFieldPath([]string{"spaces", string(spaceID)}, brief))
	if !slices.Contains(v.SpaceIDs, string(spaceID)) {
		v.SpaceIDs = append(v.SpaceIDs, string(spaceID))
		updates = append(updates, update.ByFieldName("spaceIDs", v.SpaceIDs))
	}
	return
}

func (v *UserDbo) GetFamilySpaceID() coretypes.SpaceID {
	id, _ := v.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypeFamily)
	return id
}

// GetPersonalSpaceID returns the id of the user's personal space, or "" when
// the user has none: a user who signed up through an app marked NoDefaultSpaces
// (QnAStage) gets no default Spaces, so callers must handle "". Prefer this over
// DefaultSpaceID, which is the user's chosen default and can point at a
// family/team space rather than the personal one.
func (v *UserDbo) GetPersonalSpaceID() coretypes.SpaceID {
	id, _ := v.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypePersonal)
	return id
}

// GetSpaceBriefsByType returns the all spaces matching a specific type.
//
// v.Spaces is stored data, so a legacy brief.Type (e.g. "private", since
// renamed to "personal") is canonicalized before comparison. Callers always
// pass a current, canonical t, so only the stored side needs it - see
// coretypes.CanonicalSpaceType's doctrine: stored data canonicalizes, requests
// stay strict.
func (v *UserDbo) GetSpaceBriefsByType(t coretypes.SpaceType) (spaces map[string]*UserSpaceBrief) {
	for id, brief := range v.Spaces {
		if coretypes.CanonicalSpaceType(brief.Type) == t {
			if spaces == nil {
				spaces = make(map[string]*UserSpaceBrief)
			}
			spaces[id] = brief
		}
	}
	return
}

// GetFirstSpaceBriefBySpaceType returns the id/brief of the user's first space
// of the given type. v.Spaces is stored data, so a legacy stored brief.Type
// (e.g. "private", since renamed to "personal") is canonicalized before
// comparison - otherwise a user with a legacy personal space brief would look
// like they have none, and callers such as CreateSpaceTxWorker would create a
// duplicate personal space instead of reusing the existing one.
//
// It never returns an archived space: callers open the space, add to it, or
// create one when there is none. To ask whether the user ever had a space of
// the type, use GetSpaceBriefsByType. With several spaces of the type the
// lowest ID wins, so the answer does not depend on map order.
func (v *UserDbo) GetFirstSpaceBriefBySpaceType(spaceType coretypes.SpaceType) (spaceID coretypes.SpaceID, spaceBrief *UserSpaceBrief) {
	for _, id := range slices.Sorted(maps.Keys(v.Spaces)) {
		space := v.Spaces[id]
		if coretypes.CanonicalSpaceType(space.Type) == spaceType && space.Status != dbmodels.StatusArchived {
			return coretypes.SpaceID(id), space
		}
	}
	return "", nil
}

// Validate validates user record
func (v *UserDbo) Validate() error {
	if err := v.ContactBase.Validate(); err != nil {
		return err
	}
	if err := v.SmsStats.Validate(); err != nil {
		return err
	}
	//if v.Avatar != nil {
	//	if err := v.Avatar.Validate(); err != nil {
	//		return validation.NewErrBadRecordFieldValue("avatar", err.Error())
	//	}
	//}
	//if v.Title != "" {
	//	if err := v.Names.Validate(); err != nil {
	//		return err
	//	}
	//}
	if err := v.EmailsField.Validate(); err != nil {
		return err
	}
	if err := v.PhonesField.Validate(); err != nil {
		return err
	}
	if err := v.validateEmails(); err != nil {
		return err
	}
	if err := v.validateSpaces(); err != nil {
		return err
	}
	if err := dbmodels.ValidateGender(v.Gender, true); err != nil {
		return err
	}
	//if v.Datatug != nil {
	//	if err := v.Datatug.Validate(); err != nil {
	//		return err
	//	}
	//}
	if err := v.Created.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("created", err.Error())
	}
	//if err := v.WithRelatedAndIDs.Validate(); err != nil {
	//	return err
	//}
	if err := v.WithBotUserIDs.Validate(); err != nil {
		return err
	}
	return nil
}

func (v *UserDbo) validateEmails() error {
	if strings.TrimSpace(v.Email) != v.Email {
		return validation.NewErrBadRecordFieldValue("email", "contains leading or closing spaces")
	}
	if strings.Contains(v.Email, " ") {
		return validation.NewErrBadRecordFieldValue("email", "contains space")
	}
	if v.Email != "" {
		if _, err := mail.ParseAddress(v.Email); err != nil {
			return validation.NewErrBadRecordFieldValue("email", err.Error())
		}
		if len(v.Emails) == 0 {
			return validation.NewErrBadRecordFieldValue("emails", "user record has 'email' value but 'emails' are empty")
		}
	}
	primaryEmailInEmails := false
	for emailAddress, emailProps := range v.Emails {
		if err := emailProps.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("emails[%s]", emailAddress), err.Error())
		}
		if emailAddress == v.Email {
			primaryEmailInEmails = true
		}
	}
	if v.Email != "" && !primaryEmailInEmails {
		return validation.NewErrBadRecordFieldValue("emails", "user's primary email is not in 'emails' field")
	}
	return nil
}

func (v *UserDbo) validateSpaces() error {
	if len(v.Spaces) != len(v.SpaceIDs) {
		return validation.NewErrBadRecordFieldValue("spaceIDs",
			fmt.Sprintf("len(v.Spaces) != len(v.SpaceIDs): %d != %d", len(v.Spaces), len(v.SpaceIDs)))
	}
	if len(v.Spaces) > 0 {
		for spaceID, space := range v.Spaces {
			if spaceID == "" {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("spaces['%s']", spaceID), "holds empty id")
			}
			if !slices.Contains(v.SpaceIDs, spaceID) {
				return validation.NewErrBadRecordFieldValue("spaceIDs", "missing space ContactID: "+string(spaceID))
			}
			if space == nil {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("spaces[%s]", spaceID), "brief is nil")
			}
			if err := space.Validate(); err != nil {
				// No Space title: it is user content and the error can reach logs (issue #394).
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("spaces[%s]", spaceID), err.Error())
			}
		}
	}
	if v.DefaultSpaceID != "" {
		if !slices.Contains(v.SpaceIDs, v.DefaultSpaceID) {
			return validation.NewErrBadRecordFieldValue("defaultSpaceID", "not in spaceIDs")
		}
	}
	return nil
}

// GetUserSpaceInfoByID return space info specific to the user by space ContactID
func (v *UserDbo) GetUserSpaceInfoByID(spaceID coretypes.SpaceID) *UserSpaceBrief {
	return v.Spaces[string(spaceID)]
}

func (v *UserDbo) SetBotUserID(platform const4userus.AuthProviderCode, botID, botUserID string) {
	v.AddAccount(appuser.AccountKey{
		Provider: platform,
		App:      botID,
		ID:       botUserID,
	})
}
