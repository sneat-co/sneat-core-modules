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
// account profile endpoint. Empty or malformed UID configuration registers a
// route that denies every request, so a missing host secret cannot expose
// customer details.
func RegisterOperatorCustomerProfileRoute(handle extension.HTTPHandleFunc, operatorUIDsConfig string) {
	allowlist, configured := parseOperatorUIDAllowlist(operatorUIDsConfig)
	handle(http.MethodGet, OperatorCustomerProfileRoute, func(w http.ResponseWriter, r *http.Request) {
		ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
		if err != nil {
			return
		}
		callerUID := ctx.User().GetUserID()
		if !configured || !allowlist[callerUID] {
			apicore.ReturnError(ctx, w, r, fmt.Errorf("%w: operator access is not configured", facade.ErrForbidden))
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

func parseOperatorUIDAllowlist(value string) (map[string]bool, bool) {
	if strings.TrimSpace(value) == "" {
		return nil, false
	}
	ids := strings.Split(value, ",")
	allowlist := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if !validOperatorUID(id) || allowlist[id] {
			return nil, false
		}
		allowlist[id] = true
	}
	return allowlist, len(allowlist) > 0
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
		marker := record.NewRecordWithData(record.NewKeyWithID(facade4auth.RegistrationMarkerCollection, id), &struct{}{})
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
