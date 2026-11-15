package api4userus

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/appuser"
)

type noopContactusContributor struct{}

func (noopContactusContributor) BuildSpaceCreationRecords(
	spaceID coretypes.SpaceID, _ string, _ briefs4contactus.ContactBrief, _ time.Time, _ string,
) ([]record.Record, error) {
	rec := record.NewRecordWithData(record.NewKeyWithID("contactus", "contactus_"+string(spaceID)), &struct{}{})
	rec.MarkAsChanged()
	rec.SetError(nil)
	return []record.Record{rec}, nil
}

// initUserRecordCall posts body to the init_user_record handler as the user verified by the token.
type initUserRecordCall struct {
	t  *testing.T
	db dal.DB

	// tokenEmail and tokenEmailVerified are the verified token's own email claims.
	tokenEmail         string
	tokenEmailVerified bool
}

func newInitUserRecordCall(t *testing.T, tokenProviders ...*sneatauth.AuthProviderUserInfo) *initUserRecordCall {
	t.Helper()
	previousAuth, previousUserInfo := apicore.GetAuthTokenFromHttpRequest, sneatauth.GetUserInfo
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest, sneatauth.GetUserInfo = previousAuth, previousUserInfo
	})
	facade4spaceus.RegisterContactusSpaceContributor(noopContactusContributor{})
	c := &initUserRecordCall{t: t, db: sneatcoretesting.NewMemoryDB()}
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{ProviderID: "firebase", UID: uid, Email: c.tokenEmail},
			EmailVerified:        c.tokenEmailVerified,
			ProviderUserInfo:     tokenProviders,
		}, nil
	}
	return c
}

func (c *initUserRecordCall) post(tokenUID, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.postTo(httpInitUserRecord, tokenUID, body)
}

// postTo calls the given init handler, e.g. one bound to an app by httpInitUserRecordForApp.
func (c *initUserRecordCall) postTo(handler http.HandlerFunc, tokenUID, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: tokenUID}, nil
	}
	req := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(facade.WithSneatDB(req.Context(), c.db))
	res := httptest.NewRecorder()
	handler(res, req)
	return res
}

func (c *initUserRecordCall) user(uid string) dbo4userus.UserEntry {
	c.t.Helper()
	user := dbo4userus.NewUserEntry(uid)
	if err := c.db.Get(context.Background(), user.Record); err != nil {
		c.t.Fatalf("user record %q not found: %v", uid, err)
	}
	return user
}

func (c *initUserRecordCall) requireUserAbsent(uid string) {
	c.t.Helper()
	user := dbo4userus.NewUserEntry(uid)
	if err := c.db.Get(context.Background(), user.Record); !errors.Is(err, record.ErrRecordNotFound) {
		c.t.Fatalf("user record %q must not exist, Get() err = %v", uid, err)
	}
}

func TestInitUserRecord_AccountWithoutEmailOrAuthAccountID(t *testing.T) {
	tests := []struct {
		name         string
		tokenAccount *sneatauth.AuthProviderUserInfo
		body         string
		wantAccounts []string
		wantEmail    string
	}{
		{
			name:         "phone_sign_in_without_email",
			tokenAccount: &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567", UID: "+353871234567"},
			body:         `{"authProvider":"phone","ianaTimezone":"Europe/Dublin"}`,
			wantAccounts: []string{"phone::+353871234567"},
		},
		{
			name:         "github_with_private_email_uses_provider_raw_id",
			tokenAccount: &sneatauth.AuthProviderUserInfo{ProviderID: "github.com", UID: "583231"},
			body:         `{"authProvider":"github.com","names":{"fullName":"Octo Cat"}}`,
			wantAccounts: []string{"github.com::583231"},
		},
		{
			name:         "no_account_in_body_is_derived_from_token",
			tokenAccount: &sneatauth.AuthProviderUserInfo{ProviderID: "google.com", Email: "Jane@Example.com", UID: "g-1"},
			body:         `{}`,
			wantAccounts: []string{"google.com::jane@example.com"},
			wantEmail:    "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newInitUserRecordCall(t, tt.tokenAccount)
			res := c.post("uid-1", tt.body)
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
			}
			user := c.user("uid-1")
			if got := user.Data.Accounts; !equalStrings(got, tt.wantAccounts) {
				t.Errorf("accounts = %v, want %v", got, tt.wantAccounts)
			}
			if user.Data.Email != tt.wantEmail {
				t.Errorf("email = %q, want %q", user.Data.Email, tt.wantEmail)
			}
		})
	}
}

func TestInitUserRecord_NameLessPhoneUserTitleIsNotThePhoneNumber(t *testing.T) {
	c := newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
	}
	user := c.user("uid-1")
	if user.Data.Title != "Unnamed user" {
		t.Errorf("title = %q, want %q: the title is copied into space member cards that other members see", user.Data.Title, "Unnamed user")
	}
}

// The email, its verified flag and the account in the body are claims, backed or dropped by the verified token.
func TestInitUserRecord_BodyClaimsAreCheckedAgainstVerifiedToken(t *testing.T) {
	password := &sneatauth.AuthProviderUserInfo{ProviderID: "password", Email: "jane@example.com", UID: "p1"}
	google := &sneatauth.AuthProviderUserInfo{ProviderID: "google.com", Email: "jane@example.com", UID: "g1"}
	github := &sneatauth.AuthProviderUserInfo{ProviderID: "github.com", Email: "private@example.com", UID: "583231"}
	longS := &sneatauth.AuthProviderUserInfo{ProviderID: "password", Email: "\u017Fam@x.com", UID: "p2"}
	tests := []struct {
		name          string
		tokenEmail    string
		tokenVerified bool
		providers     []*sneatauth.AuthProviderUserInfo
		body          string
		wantAccounts  []string
		wantEmail     string
		wantVerified  bool
	}{
		{
			name: "matching_body_email_is_kept", tokenEmail: "jane@example.com", tokenVerified: true,
			providers:    []*sneatauth.AuthProviderUserInfo{password},
			body:         `{"authProvider":"password","email":"Jane@Example.com","emailIsVerified":true}`,
			wantAccounts: []string{"password::jane@example.com"}, wantEmail: "jane@example.com", wantVerified: true,
		},
		{
			name: "mismatching_body_email_and_account_are_not_attached", tokenEmail: "jane@example.com", tokenVerified: true,
			providers:    []*sneatauth.AuthProviderUserInfo{google},
			body:         `{"authProvider":"password","email":"victim@example.com","emailIsVerified":true}`,
			wantAccounts: []string{"google.com::jane@example.com"}, wantEmail: "jane@example.com", wantVerified: true,
		},
		{
			name: "mismatching_body_email_with_an_unverified_token_email_stays_unverified", tokenEmail: "jane@example.com", tokenVerified: false,
			providers:    []*sneatauth.AuthProviderUserInfo{google},
			body:         `{"authProvider":"google.com","email":"victim@example.com","emailIsVerified":true}`,
			wantAccounts: []string{"google.com::jane@example.com"}, wantEmail: "jane@example.com", wantVerified: false,
		},
		{
			name: "client_cannot_mark_the_tokens_unverified_email_verified", tokenEmail: "jane@example.com", tokenVerified: false,
			providers:    []*sneatauth.AuthProviderUserInfo{password},
			body:         `{"authProvider":"password","email":"jane@example.com","emailIsVerified":true}`,
			wantAccounts: []string{"password::jane@example.com"}, wantEmail: "jane@example.com", wantVerified: false,
		},
		{
			name: "provider_email_missing_from_the_token_is_kept_unverified", tokenEmail: "", tokenVerified: false,
			providers:    []*sneatauth.AuthProviderUserInfo{github},
			body:         `{"authProvider":"github.com","email":"private@example.com","emailIsVerified":true}`,
			wantAccounts: []string{"github.com::private@example.com"}, wantEmail: "private@example.com", wantVerified: false,
		},
		{
			name: "unicode_fold_equivalent_body_email_is_not_the_tokens_address", tokenEmail: "\u017Fam@x.com", tokenVerified: true,
			providers:    []*sneatauth.AuthProviderUserInfo{longS},
			body:         `{"authProvider":"password","email":"sam@x.com","emailIsVerified":true}`,
			wantAccounts: []string{"password::\u017Fam@x.com"}, wantEmail: "\u017Fam@x.com", wantVerified: true,
		},
		{
			name: "matching_email_under_a_provider_the_token_does_not_have_derives_the_account", tokenEmail: "jane@example.com", tokenVerified: true,
			providers:    []*sneatauth.AuthProviderUserInfo{google},
			body:         `{"authProvider":"password","email":"jane@example.com"}`,
			wantAccounts: []string{"google.com::jane@example.com"}, wantEmail: "jane@example.com", wantVerified: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newInitUserRecordCall(t, tt.providers...)
			c.tokenEmail, c.tokenEmailVerified = tt.tokenEmail, tt.tokenVerified
			res := c.post("uid-1", tt.body)
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
			}
			user := c.user("uid-1")
			if !equalStrings(user.Data.Accounts, tt.wantAccounts) {
				t.Errorf("accounts = %v, want %v", user.Data.Accounts, tt.wantAccounts)
			}
			if user.Data.Email != tt.wantEmail || user.Data.EmailVerified != tt.wantVerified {
				t.Errorf("email = %q verified=%v, want %q verified=%v", user.Data.Email, user.Data.EmailVerified, tt.wantEmail, tt.wantVerified)
			}
			if _, forged := user.Data.Emails["victim@example.com"]; forged {
				t.Errorf("forged email attached: %v", user.Data.Emails)
			}
		})
	}
}

func TestInitUserRecord_UserIDComesFromTokenNotBody(t *testing.T) {
	c := newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
	res := c.post("token-uid", `{"authProvider":"phone","id":"body-uid","userID":"body-uid","uid":"body-uid"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
	}
	c.user("token-uid")
	c.requireUserAbsent("body-uid")
}

func TestInitUserRecord_AccountMissingFromBodyAndTokenStillCreatesUser(t *testing.T) {
	c := newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "firebase.unknown", UID: "x"})
	res := c.post("uid-1", `{"names":{"fullName":"No Account"}}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.Accounts; len(got) != 0 {
		t.Errorf("accounts = %v, want none", got)
	}
}

// The request the UserRequiredFieldsModal sends: names, gender, ageGroup and a timezone, with no
// authProvider and no email, for a user whose record already exists.
func TestInitUserRecord_RequiredFieldsModalRequest(t *testing.T) {
	c := newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("initial init status = %d, body: %s", res.Code, res.Body.String())
	}
	const modalBody = `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"female","ageGroup":"adult","ianaTimezone":"Europe/London"}`
	res := c.post("uid-1", modalBody)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	user := c.user("uid-1")
	if user.Data.Names == nil || user.Data.Names.FirstName != "Ada" || user.Data.Names.LastName != "Lovelace" {
		t.Errorf("names = %+v, want Ada Lovelace", user.Data.Names)
	}
	if user.Data.Title != "" {
		t.Errorf("title = %q, want the placeholder title cleared once names are known", user.Data.Title)
	}
	if user.Data.Names != nil && user.Data.Names.FullName != "Ada Lovelace" {
		t.Errorf("full name = %q, want %q", user.Data.Names.FullName, "Ada Lovelace")
	}
}

func TestInitUserRecord_FirstRequestIsTheModalRequest(t *testing.T) {
	c := newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
	res := c.post("uid-1", `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"female","ageGroup":"adult"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	user := c.user("uid-1")
	if got, want := user.Data.Accounts, []string{"phone::+353871234567"}; !equalStrings(got, want) {
		t.Errorf("accounts = %v, want %v", got, want)
	}
	if user.Data.Names == nil || user.Data.Names.FirstName != "Ada" {
		t.Errorf("names = %+v", user.Data.Names)
	}
}

func TestAuthAccountHint(t *testing.T) {
	type req = struct{ provider, email string }
	tests := []struct {
		name string
		in   req
		want appuser.AccountKey
	}{
		{"no_provider_drops_claim", req{"", "a@b.c"}, appuser.AccountKey{}},
		{"provider_only_is_a_hint", req{"phone", ""}, appuser.AccountKey{Provider: "phone"}},
		{"email_is_normalised", req{"password", "  A@B.C "}, appuser.AccountKey{Provider: "password", ID: "a@b.c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := authAccountHint(initUserRecordRequestFor(tt.in.provider, tt.in.email))
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func initUserRecordRequestFor(provider, email string) dto4userus.InitUserRecordRequest {
	return dto4userus.InitUserRecordRequest{AuthProvider: provider, Email: email}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
