package dto4userus

import (
	"fmt"
	"net/mail"
	"strings"

	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/security"
	"github.com/sneat-co/sneat-go-core/validate"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/strongoauth"
	"github.com/strongo/validation"
)

var _ facade.Request = (*InitUserRecordRequest)(nil)

type InitSpaceInfo struct {
	Type  coretypes.SpaceType `json:"type"`
	Title string              `json:"title"`
}

func (v InitSpaceInfo) Validate() error {
	if strings.TrimSpace(string(v.Type)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("type")
	}
	if strings.TrimSpace(v.Title) == "" {
		return validation.NewErrRequestIsMissingRequiredField("title")
	}
	return nil
}

// InitUserRecordRequest request
type InitUserRecordRequest struct {
	// AppID is an optional stable ID from Core's closed registration-app
	// catalog. It is an unbound client claim: it is validated against the
	// catalog and otherwise ignored. The registration app, which classifies the
	// first registration alert and selects the sign-up policy (an app marked
	// NoDefaultSpaces, e.g. AskStage, gets no default Spaces), comes only from a
	// host-bound route (RegisterHttpRoutesForApp).
	AppID           string `json:"appId,omitempty"`
	AuthProvider    string `json:"authProvider,omitempty"`
	Email           string `json:"email,omitempty"`
	EmailIsVerified bool   `json:"emailIsVerified,omitempty"`
	// Gender is optional; when set it must be one of dbmodels.Genders (the required-fields modal sends it).
	Gender       dbmodels.Gender    `json:"gender,omitempty"`
	IanaTimezone string             `json:"ianaTimezone,omitempty"`
	Names        *person.NameFields `json:"names"`

	// RemoteClient contains information about the remote client making the request.
	RemoteClient dbmodels.RemoteClientInfo `json:"remoteClient"`

	// ReferralCodes are the public referral codes the visitor opened before
	// signing up (at most MaxReferralCodes, oldest first). They are credited
	// only on the first registration in a bound app and only when a host wires
	// the registration referral hook; otherwise they are ignored.
	ReferralCodes ReferralCodes `json:"referralCodes,omitempty"`
}

// Validate validates request
func (v *InitUserRecordRequest) Validate() error {
	if v.AppID != "" {
		if _, ok := const4userus.LookupRegistrationApp(v.AppID); !ok {
			return validation.NewErrBadRequestFieldValue("appId", "unknown app ID")
		}
	}
	if v.AuthProvider != "" {
		if err := strongoauth.ValidateAuthProviderID(v.AuthProvider); err != nil {
			return validation.NewErrBadRequestFieldValue("authProvider", err.Error())
		}
	}
	if v.Names != nil {
		if err := v.Names.Validate(); err != nil {
			return fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
		}
	}
	// The refused value is not echoed: it is untrusted client text.
	if !dbmodels.IsKnownGenderOrEmpty(v.Gender) {
		return validation.NewErrBadRequestFieldValue("gender", "unknown gender")
	}
	if v.Email != "" {
		if _, err := mail.ParseAddress(v.Email); err != nil {
			return validation.NewErrBadRequestFieldValue("email", err.Error())
		}
	}
	if err := v.ReferralCodes.Validate(); err != nil {
		return err
	}
	//if v.SpaceID != nil {
	//	if err := v.SpaceID.Validate(); err != nil {
	//		return validation.NewErrBadRecordFieldValue("space", err.Error())
	//	}
	//}
	return nil
}

// CreateUserRequest DTO
type CreateUserRequest struct {
	Creator string `json:"creator"`
	Title   string `json:"title,omitempty"`
	Email   string `json:"email"`
}

// Validate validates request
func (v *CreateUserRequest) Validate() error {
	if err := validate.OptionalEmail(v.Email, "email"); err != nil {
		return err
	}
	if v.Creator == "" {
		return validation.NewErrRecordIsMissingRequiredField("creator")
	} else if !security.IsKnownHost(v.Creator) {
		return validation.NewErrBadRequestFieldValue("creator", "unknown creator: "+v.Creator)
	}
	return nil
}

// CreateUserRequestWithRemoteClientInfo a request DTO
type CreateUserRequestWithRemoteClientInfo struct {
	CreateUserRequest
	RemoteClient dbmodels.RemoteClientInfo
}
