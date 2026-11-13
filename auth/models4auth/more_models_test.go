// Copyright 2026 Sneat.app

package models4auth

import (
	"testing"
	"time"

	dalrecord "github.com/dal-go/record"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

func TestEmail_KeysAndValidation(t *testing.T) {
	// 1. NewEmailKey
	kEmpty := NewEmailKey("")
	assert.Nil(t, kEmpty.ID)
	assert.Equal(t, "emails", kEmpty.Collection())
	assert.Equal(t, "ext/emailing", kEmpty.Parent().String())

	kID := NewEmailKey("test@example.com")
	assert.Equal(t, "test@example.com", kID.ID)
	assert.Equal(t, "emails", kID.Collection())
	assert.Equal(t, "ext/emailing", kID.Parent().String())
	assert.Equal(t, "emails", EmailKind)
	assert.Equal(t, "ext/emailing", NewEmailsParentKey().String())

	// 2. NewEmail with nil data
	e := NewEmail("test@example.com", nil)
	assert.NotNil(t, e.Data)
	assert.Equal(t, "test@example.com", e.ID)

	// 3. EmailData Validate errors
	d := &EmailData{}
	assert.EqualError(t, d.Validate(), "email.Status is empty")

	d.Status = "draft"
	assert.EqualError(t, d.Validate(), "email.Subject is empty")

	d.Subject = "Subject"
	assert.EqualError(t, d.Validate(), "email.From is empty")

	d.From = "from@test.com"
	assert.EqualError(t, d.Validate(), "email.To is empty")

	d.To = "to@test.com"
	assert.True(t, d.DtCreated.IsZero())
	require.NoError(t, d.Validate())
	assert.False(t, d.DtCreated.IsZero())

	// Validate when DtCreated is already set
	fixedTime := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)
	d.DtCreated = fixedTime
	require.NoError(t, d.Validate())
	assert.Equal(t, fixedTime, d.DtCreated)
}

func TestFixContactName(t *testing.T) {
	tests := []struct {
		input   string
		isFixed bool
		output  string
	}{
		{"Bob (Bob)", true, "Bob"},
		{"Alice (Alice)", true, "Alice"},
		{"PlainName", false, "PlainName"},
		{"(LeadingParenthesis)", false, "(LeadingParenthesis)"},
		{"Middle (Parenthesis) Extra", false, "Middle (Parenthesis) Extra"},
		{"Mismatch (Bob)", false, "Mismatch (Bob)"},
		{"Short (A)", false, "Short (A)"},
	}

	for _, tt := range tests {
		fixed, s := FixContactName(tt.input)
		assert.Equal(t, tt.isFixed, fixed, "input: %s", tt.input)
		assert.Equal(t, tt.output, s, "input: %s", tt.input)
	}
}

func TestLoginCode(t *testing.T) {
	k := NewLoginCodeKey(12345)
	assert.Equal(t, LoginCodeKind, k.Collection())
	assert.Equal(t, 12345, k.ID)

	// NewLoginCode with nil data
	lc := NewLoginCode(12345, nil)
	assert.Equal(t, 12345, lc.ID)
	assert.NotNil(t, lc.Data)

	// NewLoginCode with data
	now := time.Now().UTC()
	data := &LoginCodeData{Created: now, UserID: "u1"}
	lc2 := NewLoginCode(67890, data)
	assert.Equal(t, 67890, lc2.ID)
	assert.Equal(t, "u1", lc2.Data.UserID)

	// LoginCodeToString
	assert.Equal(t, "00042", LoginCodeToString(42))
	assert.Equal(t, "12345", LoginCodeToString(12345))

	// Error variables
	assert.NotNil(t, ErrLoginCodeExpired)
	assert.NotNil(t, ErrLoginCodeAlreadyClaimed)
}

func TestLoginPin(t *testing.T) {
	kIncomplete := NewLoginPinIncompleteKey()
	assert.Nil(t, kIncomplete.ID)

	kZero := NewLoginPinKey(0)
	assert.Nil(t, kZero.ID)

	kID := NewLoginPinKey(999)
	assert.Equal(t, 999, kID.ID)

	// NewLoginPin with nil data
	lp := NewLoginPin(999, nil)
	assert.Equal(t, 999, lp.ID)
	assert.NotNil(t, lp.Data)

	// IsActive
	now := time.Now().UTC()
	pinData := &LoginPinData{Channel: "sms"}
	assert.True(t, pinData.IsActive("sms"))
	assert.False(t, pinData.IsActive("email"))

	pinData.SignedIn = now
	assert.False(t, pinData.IsActive("sms"))
}

func TestPasswordReset(t *testing.T) {
	kID := NewPasswordResetKey(12)
	assert.Equal(t, PasswordResetKind, kID.Collection())
	assert.Equal(t, 12, kID.ID)

	kIncomplete := NewPasswordResetIncompleteKey()
	assert.Nil(t, kIncomplete.ID)

	// NewPasswordReset with id == 0 and nil data
	pr0 := NewPasswordReset(0, nil)
	assert.Nil(t, pr0.Key.ID)
	assert.NotNil(t, pr0.Data)

	// NewPasswordReset with id != 0 and data
	data := &PasswordResetData{Email: "bob@test.com", Status: "pending"}
	pr1 := NewPasswordReset(12, data)
	assert.Equal(t, 12, pr1.ID)
	assert.Equal(t, "bob@test.com", pr1.Data.Email)
}

func TestTgGroup(t *testing.T) {
	data := &TgGroupData{UserGroupID: "ug-1"}
	tg := NewTgGroup(1001, data)
	assert.Equal(t, int64(1001), tg.ID)
	assert.Equal(t, "ug-1", tg.Data.UserGroupID)
}

func TestUserBrowser(t *testing.T) {
	rec := NewUserBrowserRecord()
	assert.Nil(t, rec.Key().ID)

	data := &UserBrowserData{UserID: "u-browser", UserAgent: "Firefox"}
	ub := NewUserBrowserWithIncompleteKey(data)
	assert.Nil(t, ub.Key.ID)
	assert.Equal(t, "Firefox", ub.Data.UserAgent)
}

func TestUserEmail_MethodsAndBcrypt(t *testing.T) {
	entry := NewUserEmail("  Alice@example.com ", nil)
	assert.Equal(t, "alice@example.com", entry.ID)
	assert.Equal(t, "alice@example.com", entry.GetEmail())
	assert.Equal(t, UserEmailKind, entry.Kind())
	assert.IsType(t, &UserEmailDbo{}, entry.NewEntity())

	accKey := entry.UserAccount()
	assert.Equal(t, "email", accKey.Provider)
	assert.Equal(t, "alice@example.com", accKey.ID)

	// NewUserEmailData
	dbo := NewUserEmailData(12345, true, "email")
	assert.True(t, dbo.IsConfirmed)
	assert.True(t, dbo.IsEmailConfirmed())
	assert.Equal(t, "12345", dbo.AppUserID)
	assert.Equal(t, []string{"email"}, dbo.Providers)

	// NameFields
	dbo.NameFields = person.NameFields{FirstName: "Alice", LastName: "Smith"}
	names := dbo.GetNames()
	assert.Equal(t, "Alice", names.FirstName)

	// Password set and check
	require.NoError(t, dbo.SetPassword("super-secret"))
	assert.NotEmpty(t, dbo.PasswordBcryptHash)
	assert.NoError(t, dbo.CheckPassword("super-secret"))
	assert.Error(t, dbo.CheckPassword("wrong-password"))

	// ConfirmationPin
	pin := dbo.ConfirmationPin()
	assert.NotEmpty(t, pin)
}

func TestUserEmailData_ConstructorWithData(t *testing.T) {
	dbo := &UserEmailDbo{IsConfirmed: false}
	entry := NewUserEmail("bob@example.com", dbo)
	assert.Equal(t, "bob@example.com", entry.ID)
	assert.False(t, entry.Data.IsEmailConfirmed())

	k := NewUserEmailKey("bob@example.com")
	assert.Equal(t, UserEmailKind, k.Collection())
	assert.Equal(t, "bob@example.com", k.ID)
}

func TestUserFacebook(t *testing.T) {
	fbData := &UserFacebookData{
		Email:            "fb@example.com",
		EmailIsConfirmed: true,
	}
	fbData.AccountKey = appuser.AccountKey{Provider: "fb", App: "app1", ID: "scoped1"}

	fbVal := NewUserFacebook("app1", "scoped1", fbData)
	fb := &fbVal

	fbNil := NewUserFacebook("app2", "scoped2", nil)
	assert.Equal(t, "app2:scoped2", fbNil.ID)
	assert.NotNil(t, fbNil.Data())

	assert.Equal(t, fbData.AccountKey, fb.Key())
	assert.Equal(t, fbData, fb.Data())
	assert.Equal(t, fbData, fb.FbUserData())
	assert.Equal(t, fbData, fb.AccountData())
	assert.Equal(t, fb.WithID.Record, fb.Record())

	userAcc := fb.UserAccount()
	assert.Equal(t, "fb", userAcc.Provider)
	assert.Equal(t, "app1", userAcc.App)
	assert.Equal(t, "scoped1", userAcc.ID)

	assert.Equal(t, "app1:scoped1", UserFacebookID("app1", "scoped1"))
	assert.Equal(t, "app1:scoped1", fb.StrID())

	assert.Panics(t, func() {
		fb.SetStrID("app1:scoped1")
	})

	assert.Equal(t, "fb@example.com", fbData.GetEmail())
	assert.True(t, fbData.IsEmailConfirmed())
}

func TestUserGaClient(t *testing.T) {
	ga := &GaClient{
		WithID: dalrecord.NewWithID("ga-1", dalrecord.NewKeyWithID(GaClientKind, "ga-1"), nil),
	}
	assert.Equal(t, GaClientKind, ga.Kind())
	assert.IsType(t, &GaClientEntity{}, ga.NewEntity())

	assert.Nil(t, ga.Entity())

	ent := &GaClientEntity{UserAgent: "Chrome", IpAddress: "127.0.0.1"}
	ga.SetEntity(ent)
	assert.Equal(t, ent, ga.Entity())

	ga.SetEntity(nil)
	assert.Nil(t, ga.Entity())
}

func TestUserGoogle(t *testing.T) {
	ua := NewUserAccountEntry("google-uid-1")
	ua.Data.AccountKey = appuser.AccountKey{Provider: "google", ID: "google-uid-1"}
	k := GetUserAccountKey(ua)
	assert.Equal(t, "google", k.Provider)
	assert.Equal(t, "google-uid-1", k.ID)
}

func TestUserGooglePlus(t *testing.T) {
	ent := &UserGooglePlusEntity{
		Email:       "gp@example.com",
		DisplayName: "Google Plus User",
	}
	gpKey := dalrecord.NewKeyWithID(UserGooglePlusKind, "gp-1")
	gp := dalrecord.NewDataWithID("gp-1", gpKey, ent)
	assert.Equal(t, "gp-1", gp.ID)
	assert.Equal(t, "Google Plus User", gp.Data.DisplayName)
}

func TestUserOneSignal(t *testing.T) {
	os := &UserOneSignal{
		WithID: dalrecord.NewWithID("os-1", dalrecord.NewKeyWithID(UserOneSignalKind, "os-1"), nil),
	}
	assert.Equal(t, UserOneSignalKind, os.Kind())
	assert.IsType(t, &UserOneSignalEntity{}, os.NewEntity())

	assert.Nil(t, os.Entity())

	ent := &UserOneSignalEntity{UserID: 777}
	os.SetEntity(ent)
	assert.Equal(t, ent, os.Entity())
}

func TestUserVk(t *testing.T) {
	vk := &UserVk{
		WithID: dalrecord.NewWithID(555, dalrecord.NewKeyWithID(UserVkKind, 555), nil),
	}
	assert.Equal(t, UserVkKind, vk.Kind())
	assert.IsType(t, &UserVkEntity{}, vk.NewEntity())

	assert.Nil(t, vk.Entity())

	ent := &UserVkEntity{FirstName: "Ivan", LastName: "Petrov"}
	vk.SetEntity(ent)
	assert.Equal(t, ent, vk.Entity())

	vk.SetEntity(nil)
	assert.Nil(t, vk.Entity())
}
