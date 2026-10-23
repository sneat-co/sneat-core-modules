package api4auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/auth/token4auth"
	"github.com/sneat-co/sneat-core-modules/auth/unsorted4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestAuth_GoogleAndVkPanics(t *testing.T) {
	assert.Panics(t, func() {
		handleSignedInWithGooglePlus(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), token4auth.AuthInfo{})
	})
	assert.Panics(t, func() {
		handleSignedWithVK(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), token4auth.AuthInfo{})
	})
}

func TestReturnToken(t *testing.T) {
	ctx := context.Background()

	// 1. IsAdminClaim
	claims := TokenClaims{}
	assert.False(t, claims.IsAdmin())
	IsAdminClaim()(&claims)
	assert.True(t, claims.IsAdmin())

	// 2. ReturnToken with IsAdminClaim -> BadRequest
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	ReturnToken(ctx, w, r, "u1", "", IsAdminClaim())
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 3. ReturnToken with IssueAuthToken error
	prevIssue := token4auth.IssueAuthToken
	t.Cleanup(func() { token4auth.IssueAuthToken = prevIssue })

	token4auth.IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "", errors.New("issue err")
	}
	w = httptest.NewRecorder()
	ReturnToken(ctx, w, r, "u1", "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 4. ReturnToken success
	token4auth.IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "fake-token-123", nil
	}
	w = httptest.NewRecorder()
	ReturnToken(ctx, w, r, "u1", "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"fake-token-123"`)
}

func TestApiAuth_AuthOnly_OptionalAuth_AdminOnly(t *testing.T) {
	ctx := context.Background()
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = prevAuth })

	// AuthOnly with failure
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return nil, errors.New("auth fail")
	}
	called := false
	handler := AuthOnly(func(ctx context.Context, w http.ResponseWriter, r *http.Request, authInfo token4auth.AuthInfo) {
		called = true
	})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	handler(ctx, w, r)
	assert.False(t, called)

	// AuthOnly with success
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	handler(ctx, w, r)
	assert.True(t, called)

	// OptionalAuth with failure
	called = false
	optHandler := OptionalAuth(func(ctx context.Context, w http.ResponseWriter, r *http.Request, authInfo token4auth.AuthInfo) {
		called = true
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return nil, errors.New("optional auth fail")
	}
	w = httptest.NewRecorder()
	optHandler(ctx, w, r)
	assert.False(t, called)

	// OptionalAuth with anonymous (token == nil)
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return nil, nil
	}
	optHandler(ctx, w, r)
	assert.True(t, called)

	// OptionalAuth with non-anonymous
	called = false
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u2"}, nil
	}
	optHandler(ctx, w, r)
	assert.True(t, called)

	// AdminOnly with auth failure
	called = false
	adminHandler := AdminOnly(func(ctx context.Context, w http.ResponseWriter, r *http.Request, authInfo token4auth.AuthInfo) {
		called = true
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return nil, errors.New("admin auth fail")
	}
	w = httptest.NewRecorder()
	adminHandler(ctx, w, r)
	assert.False(t, called)

	// AdminOnly with non-admin user
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "regular-user", IsAdmin: false}, nil
	}
	w = httptest.NewRecorder()
	adminHandler(ctx, w, r)
	assert.False(t, called)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// AdminOnly with admin user
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "admin-user", IsAdmin: true}, nil
	}
	w = httptest.NewRecorder()
	adminHandler(ctx, w, r)
	assert.True(t, called)

	// AuthOnlyWithUser with empty userID from AuthOnly
	called = false
	userHandler := AuthOnlyWithUser(func(ctx context.Context, w http.ResponseWriter, r *http.Request, authInfo token4auth.AuthInfo, user dbo4userus.UserEntry) {
		called = true
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: ""}, nil
	}
	w = httptest.NewRecorder()
	userHandler(ctx, w, r)
	assert.False(t, called)

	// AuthOnlyWithUser when common4all.GetUserID returns empty string (forbidden other user)
	called = false
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "user1", IsAdmin: false}, nil
	}
	rOtherUser := httptest.NewRequest(http.MethodGet, "/?user=user2", nil)
	w = httptest.NewRecorder()
	userHandler(ctx, w, rOtherUser)
	assert.False(t, called)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// Mock UserDal
type mockUserDal struct {
	unsorted4auth.UserDal
	createAnonUserFunc func(ctx context.Context) (dbo4userus.UserEntry, error)
}

func (m *mockUserDal) CreateAnonymousUser(ctx context.Context) (dbo4userus.UserEntry, error) {
	if m.createAnonUserFunc != nil {
		return m.createAnonUserFunc(ctx)
	}
	return dbo4userus.NewUserEntry("anon-user"), nil
}

// Mock LoginCodeDal
type mockLoginCodeDal struct {
	unsorted4auth.LoginCodeDal
	claimCodeFunc func(ctx context.Context, code int) (string, error)
}

func (m *mockLoginCodeDal) ClaimLoginCode(ctx context.Context, code int) (string, error) {
	if m.claimCodeFunc != nil {
		return m.claimCodeFunc(ctx, code)
	}
	return "claimed-user", nil
}

// Mock LoginPinDal
type mockLoginPinDal struct {
	unsorted4auth.LoginPinDal
	getPinFunc    func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.LoginPin, error)
	createPinFunc func(ctx context.Context, tx dal.ReadwriteTransaction, channel, gaClientID, createdUserID string) (models4auth.LoginPin, error)
}

func (m *mockLoginPinDal) GetLoginPinByID(ctx context.Context, tx dal.ReadSession, id int) (models4auth.LoginPin, error) {
	if m.getPinFunc != nil {
		return m.getPinFunc(ctx, tx, id)
	}
	return models4auth.LoginPin{ID: id}, nil
}

func (m *mockLoginPinDal) CreateLoginPin(ctx context.Context, tx dal.ReadwriteTransaction, channel, gaClientID, createdUserID string) (models4auth.LoginPin, error) {
	if m.createPinFunc != nil {
		return m.createPinFunc(ctx, tx, channel, gaClientID, createdUserID)
	}
	return models4auth.LoginPin{ID: 123}, nil
}

// Mock UserEmailDal
type mockUserEmailDal struct {
	unsorted4auth.UserEmailDal
	getEmailFunc func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error)
}

func (m *mockUserEmailDal) GetUserEmailByID(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
	if m.getEmailFunc != nil {
		return m.getEmailFunc(ctx, tx, email)
	}
	return models4auth.NewUserEmail(email, nil), nil
}

// Mock PasswordResetDal
type mockPasswordResetDal struct {
	unsorted4auth.PasswordResetDal
	createResetFunc func(ctx context.Context, tx dal.ReadwriteTransaction, entity *models4auth.PasswordResetData) (models4auth.PasswordReset, error)
	getResetFunc    func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error)
}

func (m *mockPasswordResetDal) CreatePasswordResetByID(ctx context.Context, tx dal.ReadwriteTransaction, entity *models4auth.PasswordResetData) (models4auth.PasswordReset, error) {
	if m.createResetFunc != nil {
		return m.createResetFunc(ctx, tx, entity)
	}
	return models4auth.NewPasswordReset(456, entity), nil
}

func (m *mockPasswordResetDal) GetPasswordResetByID(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error) {
	if m.getResetFunc != nil {
		return m.getResetFunc(ctx, tx, id)
	}
	return models4auth.NewPasswordReset(id, nil), nil
}

// Mock UserGoogleDal
type mockUserGoogleDal struct {
	unsorted4auth.UserGoogleDal
	getUserFunc    func(ctx context.Context, id string) (models4auth.UserAccountEntry, error)
	deleteUserFunc func(ctx context.Context, id string) error
}

func (m *mockUserGoogleDal) GetUserGoogleByID(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
	if m.getUserFunc != nil {
		return m.getUserFunc(ctx, id)
	}
	return models4auth.UserAccountEntry{}, record.ErrRecordNotFound
}

func (m *mockUserGoogleDal) DeleteUserGoogle(ctx context.Context, id string) error {
	if m.deleteUserFunc != nil {
		return m.deleteUserFunc(ctx, id)
	}
	return nil
}

// Mock UserFacebookDal
type mockUserFacebookDal struct {
	unsorted4auth.UserFacebookDal
	getFbUserFunc    func(ctx context.Context, app, id string) (models4auth.UserFacebook, error)
	deleteFbUserFunc func(ctx context.Context, app, id string) error
}

func (m *mockUserFacebookDal) GetFbUserByFbID(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
	if m.getFbUserFunc != nil {
		return m.getFbUserFunc(ctx, app, id)
	}
	return models4auth.UserFacebook{}, record.ErrRecordNotFound
}

func (m *mockUserFacebookDal) DeleteFbUser(ctx context.Context, app, id string) error {
	if m.deleteFbUserFunc != nil {
		return m.deleteFbUserFunc(ctx, app, id)
	}
	return nil
}

func TestAuth_Anonymous(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)
	ctxErr := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated db provider error")
	})

	prevUser := unsorted4auth.User
	prevGetUser := dal4userus.GetUserByID
	prevIssue := token4auth.IssueAuthToken
	t.Cleanup(func() {
		unsorted4auth.User = prevUser
		dal4userus.GetUserByID = prevGetUser
		token4auth.IssueAuthToken = prevIssue
	})

	token4auth.IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "token-ok", nil
	}

	// 1. handleSignUpAnonymously: CreateAnonymousUser error
	mUser := &mockUserDal{
		createAnonUserFunc: func(ctx context.Context) (dbo4userus.UserEntry, error) {
			return dbo4userus.UserEntry{}, errors.New("create err")
		},
	}
	unsorted4auth.User = mUser
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/anonymous-sign-up", nil)
	handleSignUpAnonymously(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 2. handleSignUpAnonymously: SaveUserBrowser error (UserAgent non-empty and simulated db error)
	mUser.createAnonUserFunc = func(ctx context.Context) (dbo4userus.UserEntry, error) {
		return dbo4userus.NewUserEntry("anon-u1"), nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-up", nil)
	r.Header.Set("User-Agent", "Mozilla/5.0")
	handleSignUpAnonymously(ctxErr, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 3. handleSignUpAnonymously: success (empty UserAgent skips DB)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-up", nil)
	handleSignUpAnonymously(ctx, w, r)
	assert.Equal(t, http.StatusOK, w.Code)

	// 4. handleSignInAnonymous: empty user parameter
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", nil)
	handleSignInAnonymous(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 5. handleSignInAnonymous: user not found (record.ErrRecordNotFound)
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, record.ErrRecordNotFound
	}
	form := url.Values{"user": {"u-notfound"}}
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInAnonymous(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 6. handleSignInAnonymous: generic GetUserByID error
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, errors.New("db fail")
	}
	form = url.Values{"user": {"u-err"}}
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInAnonymous(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 7. handleSignInAnonymous: user is not anonymous
	userEntry := dbo4userus.NewUserEntry("u-not-anon")
	userEntry.Data.IsAnonymous = false
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return userEntry, nil
	}
	form = url.Values{"user": {"u-not-anon"}}
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInAnonymous(ctx, w, r)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// 8. handleSignInAnonymous: user is anonymous, but SaveUserBrowser fails (UserAgent non-empty with ctxErr)
	userEntry.Data.IsAnonymous = true
	form = url.Values{"user": {"u-anon"}}
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("User-Agent", "Mozilla/5.0")
	w = httptest.NewRecorder()
	handleSignInAnonymous(ctxErr, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 9. handleSignInAnonymous: user is anonymous, success (empty UserAgent)
	r = httptest.NewRequest(http.MethodPost, "/anonymous-sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInAnonymous(ctx, w, r)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAuth_Code(t *testing.T) {
	ctx := context.Background()

	prevCode := unsorted4auth.LoginCode
	prevIssue := token4auth.IssueAuthToken
	t.Cleanup(func() {
		unsorted4auth.LoginCode = prevCode
		token4auth.IssueAuthToken = prevIssue
	})
	token4auth.IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "code-token", nil
	}

	// 1. Missing code
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/sign-in", nil)
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 2. Not an integer
	form := url.Values{"code": {"abc"}}
	r = httptest.NewRequest(http.MethodPost, "/sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 3. Integer is 0
	form = url.Values{"code": {"0"}}
	r = httptest.NewRequest(http.MethodPost, "/sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 4. ClaimLoginCode ErrLoginCodeExpired
	mCode := &mockLoginCodeDal{
		claimCodeFunc: func(ctx context.Context, code int) (string, error) {
			return "", models4auth.ErrLoginCodeExpired
		},
	}
	unsorted4auth.LoginCode = mCode
	form = url.Values{"code": {"12345"}}
	r = httptest.NewRequest(http.MethodPost, "/sign-in", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, "expired", w.Body.String())

	// 5. ClaimLoginCode ErrLoginCodeAlreadyClaimed
	mCode.claimCodeFunc = func(ctx context.Context, code int) (string, error) {
		return "", models4auth.ErrLoginCodeAlreadyClaimed
	}
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, "claimed", w.Body.String())

	// 6. ClaimLoginCode generic error
	mCode.claimCodeFunc = func(ctx context.Context, code int) (string, error) {
		return "", errors.New("claim fail")
	}
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 7. ClaimLoginCode success with mismatched authInfo.UserID
	mCode.claimCodeFunc = func(ctx context.Context, code int) (string, error) {
		return "user-from-code", nil
	}
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{UserID: "other-user"})
	assert.Equal(t, http.StatusOK, w.Code)

	// 8. ClaimLoginCode success with empty authInfo.UserID
	w = httptest.NewRecorder()
	handleSignInWithCode(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAuth_LoginId(t *testing.T) {
	prevPin := unsorted4auth.LoginPin
	t.Cleanup(func() {
		unsorted4auth.LoginPin = prevPin
	})

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)

	// 1. Invalid id in query string (not decodable)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/login-id?id=invalid-id!", nil)
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 2. loginID != 0, GetLoginPinByID not found -> 500
	mPin := &mockLoginPinDal{
		getPinFunc: func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.LoginPin, error) {
			return models4auth.LoginPin{}, record.ErrRecordNotFound
		},
	}
	unsorted4auth.LoginPin = mPin
	encodedID := common4all.EncodeIntID(999)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id?id="+encodedID, nil)
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 3. loginID != 0, GetLoginPinByID succeeds and pin is active -> returnLoginID
	pinData := &models4auth.LoginPinData{Created: time.Now()}
	mPin.getPinFunc = func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.LoginPin, error) {
		return models4auth.NewLoginPin(id, pinData), nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id?id="+encodedID, nil)
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, encodedID, w.Body.String())

	// 4. Request body read error -> BadRequestError
	errReader := &errorReader{}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", errReader)
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 5. gaClientID too long (>100)
	longGA := strings.Repeat("a", 101)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", strings.NewReader(longGA))
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 6. gaClientID wrong dot count
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", strings.NewReader("no-dot"))
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 7. CreateLoginPin fails inside transaction
	mPin.createPinFunc = func(ctx context.Context, tx dal.ReadwriteTransaction, channel, gaClientID, createdUserID string) (models4auth.LoginPin, error) {
		return models4auth.LoginPin{}, errors.New("create pin fail")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", strings.NewReader("GA1.2"))
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 8. RunReadwriteTransaction fails (db provider error)
	ctxErr := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated db provider error")
	})
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", strings.NewReader("GA1.2"))
	handleAuthLoginId(ctxErr, w, r, token4auth.AuthInfo{})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 9. Success creating login ID with valid GA client ID
	mPin.createPinFunc = func(ctx context.Context, tx dal.ReadwriteTransaction, channel, gaClientID, createdUserID string) (models4auth.LoginPin, error) {
		return models4auth.NewLoginPin(555, &models4auth.LoginPinData{Created: time.Now()}), nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/login-id", strings.NewReader("GA1.2"))
	handleAuthLoginId(ctx, w, r, token4auth.AuthInfo{UserID: "u-creator"})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, common4all.EncodeIntID(555), w.Body.String())
	// 10. Response writer error in returnLoginID
	fw := &failingResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	handleAuthLoginId(ctx, fw, r, token4auth.AuthInfo{UserID: "u-creator"})
}

type failingResponseWriter struct {
	*httptest.ResponseRecorder
}

func (failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failure")
}

type errorReader struct{}

func (errorReader) Read(p []byte) (n int, err error) {
	return 0, errors.New("read error")
}

func TestAuth_Email(t *testing.T) {
	prevEmail := unsorted4auth.UserEmail
	prevReset := unsorted4auth.PasswordReset
	prevGetUser := dal4userus.GetUserByID
	prevIssue := token4auth.IssueAuthToken
	t.Cleanup(func() {
		unsorted4auth.UserEmail = prevEmail
		unsorted4auth.PasswordReset = prevReset
		dal4userus.GetUserByID = prevGetUser
		token4auth.IssueAuthToken = prevIssue
	})
	token4auth.IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "email-token", nil
	}

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)

	// --- 1. handleRequestPasswordReset ---
	// UserEmail not found -> 403
	mEmail := &mockUserEmailDal{
		getEmailFunc: func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
			return models4auth.UserEmailEntry{}, record.ErrRecordNotFound
		},
	}
	unsorted4auth.UserEmail = mEmail
	form := url.Values{"email": {"notfound@test.com"}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/request-password-reset", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleRequestPasswordReset(ctx, w, r)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Transaction fails (CreatePasswordResetByID error)
	mReset := &mockPasswordResetDal{
		createResetFunc: func(ctx context.Context, tx dal.ReadwriteTransaction, entity *models4auth.PasswordResetData) (models4auth.PasswordReset, error) {
			return models4auth.PasswordReset{}, errors.New("create reset fail")
		},
	}
	unsorted4auth.PasswordReset = mReset
	mEmail.getEmailFunc = func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
		ue := models4auth.NewUserEmail(email, nil)
		ue.Data.AppUserID = "u1"
		return ue, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/request-password-reset", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleRequestPasswordReset(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// Success
	mReset.createResetFunc = func(ctx context.Context, tx dal.ReadwriteTransaction, entity *models4auth.PasswordResetData) (models4auth.PasswordReset, error) {
		return models4auth.NewPasswordReset(101, entity), nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/request-password-reset", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleRequestPasswordReset(ctx, w, r)
	assert.Equal(t, http.StatusOK, w.Code)

	// --- 2. handleChangePasswordAndSignIn2 ---
	// Bad pin (not int)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"bad"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Empty pwd
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {""}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// PasswordReset not found -> 403
	mReset.getResetFunc = func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error) {
		return models4auth.PasswordReset{}, record.ErrRecordNotFound
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {"secret"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// PasswordReset generic error -> 500
	mReset.getResetFunc = func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error) {
		return models4auth.PasswordReset{}, errors.New("reset get fail")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {"secret"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// Transaction failure (tx.GetMulti fails with incomplete key)
	pwdResetIncomplete := models4auth.NewPasswordReset(101, &models4auth.PasswordResetData{
		Email: "u1@test.com",
		OwnedByUserWithID: appuser.OwnedByUserWithID{
			AppUserID: "",
		},
	})
	mReset.getResetFunc = func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error) {
		return pwdResetIncomplete, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {"secret"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// tx.GetMulti fails (simulated DB failure)
	fdb := faultyDB{DB: memDB, failGetMulti: true}
	ctxFaulty := facade.WithSneatDB(context.Background(), fdb)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {"secret"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctxFaulty, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// Prepopulate records in memDB for successful change password
	pwdResetData := &models4auth.PasswordResetData{
		Email:             "u1@test.com",
		OwnedByUserWithID: appuser.NewOwnedByUserWithID("u1", time.Now()),
	}
	pwdReset := models4auth.NewPasswordReset(101, pwdResetData)
	mReset.getResetFunc = func(ctx context.Context, tx dal.ReadSession, id int) (models4auth.PasswordReset, error) {
		return pwdReset, nil
	}
	userRecord := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderMale,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Test"},
			},
			Status: dbmodels.StatusActive,
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	})
	userEmailRecord := models4auth.NewUserEmail("u1@test.com", nil)

	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.SetMulti(c, []record.Record{userRecord.Record, userEmailRecord.Record, pwdReset.Record})
	}))

	// SetPassword fails with too long password
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {strings.Repeat("A", 80)}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// Success
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/change-password", strings.NewReader(url.Values{"pin": {"101"}, "pwd": {"secret"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleChangePasswordAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusOK, w.Code)

	// --- 3. handleConfirmEmailAndSignIn2 ---
	// Empty email -> 400
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {""}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Empty pin -> 400
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"a@b.com"}, "pin": {""}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// UserEmail not found -> 400
	mEmail.getEmailFunc = func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
		return models4auth.UserEmailEntry{}, record.ErrRecordNotFound
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"a@b.com"}, "pin": {"1234"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// UserEmail generic error -> 500
	mEmail.getEmailFunc = func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
		return models4auth.UserEmailEntry{}, errors.New("db fail")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"a@b.com"}, "pin": {"1234"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// dal4userus.GetUserByID error -> 500
	ueValid := models4auth.NewUserEmail("valid@test.com", nil)
	ueValid.Data.AppUserID = "u-conf"
	ueValid.Data.PasswordBcryptHash = []byte("hash-secret")
	pin := ueValid.Data.ConfirmationPin()
	mEmail.getEmailFunc = func(ctx context.Context, tx dal.ReadSession, email string) (models4auth.UserEmailEntry, error) {
		return ueValid, nil
	}
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, errors.New("user lookup err")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"valid@test.com"}, "pin": {pin}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return userRecord, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"valid@test.com"}, "pin": {"wrong-pin"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Success
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/confirm-email", strings.NewReader(url.Values{"email": {"valid@test.com"}, "pin": {pin}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handleConfirmEmailAndSignIn2(ctx, w, r)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAuth_Disconnect(t *testing.T) {
	prevUserWorker := dal4userus.RunUserWorker
	prevGetUser := dal4userus.GetUserByID
	prevGoogle := unsorted4auth.UserGoogle
	prevFb := unsorted4auth.UserFacebook
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() {
		dal4userus.RunUserWorker = prevUserWorker
		dal4userus.GetUserByID = prevGetUser
		unsorted4auth.UserGoogle = prevGoogle
		unsorted4auth.UserFacebook = prevFb
		apicore.GetAuthTokenFromHttpRequest = prevAuth
	})

	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u-disc"}, nil
	}

	// 1. disconnectRequest.Validate()
	assert.NoError(t, (disconnectRequest{}).Validate())

	// 2. Sentinels
	assert.NotNil(t, ErrUnauthorized)
	assert.NotNil(t, ErrBadRequest)

	// 3. RunUserWorker error
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, userRecordMustExists bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return errors.New("worker err")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/disconnect?provider=google", nil)
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// Setup normal worker invocation
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, userRecordMustExists bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return worker(ctx, nil, nil)
	}

	// 4. GetUserByID error inside worker
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, errors.New("get user err")
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 5. Unknown provider inside worker
	appUser := dbo4userus.NewUserEntry("u-disc")
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return appUser, nil
	}
	w = httptest.NewRecorder()
	rUnknown := httptest.NewRequest(http.MethodPost, "/disconnect?provider=unknown-provider", nil)
	handleDisconnect(context.Background(), w, rUnknown, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 6. User does not have account for provider
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.GoogleAuthProvider, nil)
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 6b. GoogleAuthProvider: GetAccount error (multiple google accounts)
	appUser.Data.Accounts = []string{"google:1", "google:2"}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 7. GoogleAuthProvider: user has account, GetUserGoogleByID error (not NotFound)
	appUser.Data.Accounts = []string{"google:g-123"}
	mGoogle := &mockUserGoogleDal{
		getUserFunc: func(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
			return models4auth.UserAccountEntry{}, errors.New("google db err")
		},
	}
	unsorted4auth.UserGoogle = mGoogle
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 8. GoogleAuthProvider: user has account, userGoogle.Data.GetAppUserID() == appUser.ID, DeleteUserGoogle error
	userGoogleEntry := models4auth.NewUserAccountEntry("g-123")
	userGoogleEntry.Data.SetAppUserID("u-disc")
	userGoogleEntry.Data.AccountKey = appuser.AccountKey{Provider: const4userus.GoogleAuthProvider, ID: "g-123"}
	mGoogle.getUserFunc = func(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
		return userGoogleEntry, nil
	}
	mGoogle.deleteUserFunc = func(ctx context.Context, id string) error {
		return errors.New("delete google fail")
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 9. GoogleAuthProvider: user has account, userGoogle.Data.GetAppUserID() != appUser.ID (mismatch branch)
	userGoogleMismatch := models4auth.NewUserAccountEntry("g-123")
	userGoogleMismatch.Data.SetAppUserID("other-user")
	userGoogleMismatch.Data.AccountKey = appuser.AccountKey{Provider: const4userus.GoogleAuthProvider, ID: "g-123"}
	mGoogle.getUserFunc = func(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
		return userGoogleMismatch, nil
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 10. GoogleAuthProvider: user has account, userGoogle not found, delete succeeds
	appUser.Data.Accounts = []string{"google:g-123"}
	mGoogle.getUserFunc = func(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
		return models4auth.UserAccountEntry{}, record.ErrRecordNotFound
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 11. GoogleAuthProvider: success with delete
	appUser.Data.Accounts = []string{"google:g-123"}
	mGoogle.getUserFunc = func(ctx context.Context, id string) (models4auth.UserAccountEntry, error) {
		return userGoogleEntry, nil
	}
	mGoogle.deleteUserFunc = func(ctx context.Context, id string) error {
		return nil
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, r, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 11b. FacebookAuthProvider: GetAccount error (multiple facebook accounts)
	appUser.Data.Accounts = []string{"fb:1", "facebook:1", "facebook:2"}
	w = httptest.NewRecorder()
	rFb := httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.FacebookAuthProvider, nil)
	handleDisconnect(context.Background(), w, rFb, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 12. FacebookAuthProvider: GetFbUserByFbID error (not NotFound)
	appUser.Data.Accounts = []string{"fb:fb-123", "facebook:fb-123"}
	mFb := &mockUserFacebookDal{
		getFbUserFunc: func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
			return models4auth.UserFacebook{}, errors.New("fb db err")
		},
	}
	unsorted4auth.UserFacebook = mFb
	w = httptest.NewRecorder()
	rFb = httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.FacebookAuthProvider, nil)
	handleDisconnect(context.Background(), w, rFb, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 13. FacebookAuthProvider: userFb.FbUserData().GetAppUserID() == appUser.ID, DeleteFbUser error
	appUser.Data.Accounts = []string{"fb:fb-123", "facebook:fb-123"}
	fbData := &models4auth.UserFacebookData{
		AccountDataBase: appuser.AccountDataBase{
			AccountKey: appuser.AccountKey{Provider: "fb", App: "fb-app", ID: "fb-123"},
		},
		OwnedByUserWithID: appuser.NewOwnedByUserWithID("u-disc", time.Now()),
	}
	userFb := models4auth.NewUserFacebook("fb-app", "fb-123", fbData)
	mFb.getFbUserFunc = func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
		return userFb, nil
	}
	mFb.deleteFbUserFunc = func(ctx context.Context, app, id string) error {
		return errors.New("delete fb fail")
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, rFb, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 14. FacebookAuthProvider: userFb.FbUserData().GetAppUserID() != appUser.ID (mismatch branch)
	appUser.Data.Accounts = []string{"fb:fb-123", "facebook:fb-123"}
	fbMismatchData := &models4auth.UserFacebookData{
		AccountDataBase: appuser.AccountDataBase{
			AccountKey: appuser.AccountKey{Provider: "fb", App: "fb-app", ID: "fb-123"},
		},
		OwnedByUserWithID: appuser.NewOwnedByUserWithID("other-u", time.Now()),
	}
	userFbMismatch := models4auth.NewUserFacebook("fb-app", "fb-123", fbMismatchData)
	mFb.getFbUserFunc = func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
		return userFbMismatch, nil
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, rFb, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 15. FacebookAuthProvider: userFb not found, delete succeeds
	appUser.Data.Accounts = []string{"fb:fb-123", "facebook:fb-123"}
	mFb.getFbUserFunc = func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
		return models4auth.UserFacebook{}, record.ErrRecordNotFound
	}
	mFb.deleteFbUserFunc = func(ctx context.Context, app, id string) error {
		return nil
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, rFb, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 15b. FacebookMessengerAuthProvider: GetAccount error (multiple accounts)
	appUser.Data.Accounts = []string{"fbm:1", "facebook:1", "facebook:2"}
	w = httptest.NewRecorder()
	rFbm := httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.FacebookMessengerAuthProvider, nil)
	handleDisconnect(context.Background(), w, rFbm, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 15c. FacebookMessengerAuthProvider: deleteFbUser error
	appUser.Data.Accounts = []string{"fbm:fb-123", "facebook:fb-123"}
	mFb.getFbUserFunc = func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
		return userFb, nil
	}
	mFb.deleteFbUserFunc = func(ctx context.Context, app, id string) error {
		return errors.New("delete fbm fail")
	}
	w = httptest.NewRecorder()
	handleDisconnect(context.Background(), w, rFbm, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	// 16. FacebookMessengerAuthProvider: success
	appUser.Data.Accounts = []string{"fbm:fb-123", "facebook:fb-123"}
	mFb.deleteFbUserFunc = func(ctx context.Context, app, id string) error {
		return nil
	}
	mFb.getFbUserFunc = func(ctx context.Context, app, id string) (models4auth.UserFacebook, error) {
		return userFb, nil
	}
	w = httptest.NewRecorder()
	rFbm = httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.FacebookMessengerAuthProvider, nil)
	handleDisconnect(context.Background(), w, rFbm, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)

	// 17. Known provider with default case in switch (e.g. Telegram)
	appUser.Data.Accounts = []string{"telegram:tg-123"}
	w = httptest.NewRecorder()
	rOther := httptest.NewRequest(http.MethodPost, "/disconnect?provider="+const4userus.TelegramAuthProvider, nil)
	handleDisconnect(context.Background(), w, rOther, token4auth.AuthInfo{UserID: "u-disc"})
	assert.Equal(t, http.StatusNoContent, w.Code)
}

type faultyTx struct {
	dal.ReadwriteTransaction
	failGetMulti bool
}

func (f *faultyTx) GetMulti(ctx context.Context, records []record.Record) error {
	if f.failGetMulti {
		return errors.New("simulated GetMulti failure")
	}
	return f.ReadwriteTransaction.GetMulti(ctx, records)
}

type faultyDB struct {
	dal.DB
	failGetMulti bool
}

func (f faultyDB) RunReadwriteTransaction(ctx context.Context, ftx func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return ftx(txCtx, &faultyTx{ReadwriteTransaction: tx, failGetMulti: f.failGetMulti})
	}, options...)
}
