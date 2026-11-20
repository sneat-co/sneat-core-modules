package api4userus

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

const OperatorCustomerProfileRoute = "/v0/users/operator_customer_profile"

var operatorUIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// OperatorCustomerProfile is the deliberately small private projection used
// by authorized Sneat operators. It is not the full UserDbo.
type OperatorCustomerProfile struct {
	FullName       string                        `json:"fullName,omitempty"`
	Email          string                        `json:"email,omitempty"`
	EmailVerified  bool                          `json:"emailVerified"`
	CreatedAt      time.Time                     `json:"createdAt,omitempty"`
	RegisteredApps []facade4auth.RegistrationApp `json:"registeredApps,omitempty"`
}

// RegisterOperatorCustomerProfileRoute registers the server-authorized
// account profile endpoint. Only the platform admin may call it: the caller's
// verified auth token must pass sneatauth.IsPlatformAdmin (verified
// alex@sneat.co email, Google sign-in).
//
// Deprecated parameter: operatorUIDsConfig is ignored. The UID allow-list
// (SNEAT_OPERATOR_UIDS) was replaced by the shared admin rule on 2026-11-20;
// the parameter stays only so existing callers compile.
func RegisterOperatorCustomerProfileRoute(handle extension.HTTPHandleFunc, operatorUIDsConfig string) {
	_ = operatorUIDsConfig
	handle(http.MethodGet, OperatorCustomerProfileRoute, func(w http.ResponseWriter, r *http.Request) {
		ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.NoContentAuthRequired)
		if err != nil {
			return
		}
		if !sneatauth.IsPlatformAdmin(sneatauth.AuthTokenFromContext(ctx)) {
			apicore.ReturnError(ctx, w, r, fmt.Errorf("%w: platform admin only", facade.ErrForbidden))
			return
		}
		targetUID := strings.TrimSpace(r.URL.Query().Get("userID"))
		if !validOperatorUID(targetUID) {
			apicore.ReturnError(ctx, w, r, facade.ErrBadRequest)
			return
		}
		profile, err := readOperatorCustomerProfile(ctx, targetUID)
		if err != nil {
			if record.IsNotFound(err) {
				http.NotFound(w, r)
				return
			}
			apicore.ReturnError(ctx, w, r, err)
			return
		}
		apicore.ReturnJSON(ctx, w, r, http.StatusOK, nil, profile)
	})
}

func validOperatorUID(uid string) bool { return operatorUIDPattern.MatchString(uid) }

func readOperatorCustomerProfile(ctx facade.ContextWithUser, targetUID string) (OperatorCustomerProfile, error) {
	user, err := dal4userus.GetUserByID(ctx, nil, targetUID)
	if err != nil {
		return OperatorCustomerProfile{}, err
	}
	fullName := ""
	if user.Data.Names != nil {
		fullName = user.Data.Names.GetFullName()
	}
	profile := OperatorCustomerProfile{
		FullName:      fullName,
		Email:         user.Data.Email,
		EmailVerified: user.Data.EmailVerified,
		CreatedAt:     user.Data.CreatedAt,
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return OperatorCustomerProfile{}, err
	}
	for _, app := range facade4auth.RegistrationApps() {
		id, err := facade4auth.RegistrationMarkerID(targetUID, app.ID)
		if err != nil {
			return OperatorCustomerProfile{}, err
		}
		marker := record.NewRecordWithData(facade4auth.RegistrationMarkerKey(id), &struct{}{})
		if err := db.Get(ctx, marker); err != nil {
			if record.IsNotFound(err) {
				continue
			}
			return OperatorCustomerProfile{}, fmt.Errorf("failed to read profile registration state: %w", err)
		}
		profile.RegisteredApps = append(profile.RegisteredApps, app)
	}
	return profile, nil
}
