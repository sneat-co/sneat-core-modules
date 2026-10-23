package facade4auth

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

var testRemoteClient = dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}

func TestValidateUserToCreate(t *testing.T) {
	tests := []struct {
		name    string
		in      dto4auth.DataToCreateUser
		wantErr string
	}{
		{"no_account_is_valid", dto4auth.DataToCreateUser{RemoteClient: testRemoteClient}, ""},
		{"provider_hint_without_id_is_valid", dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "phone"}, RemoteClient: testRemoteClient}, ""},
		{"full_account_is_valid", dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", ID: "a@b.c"}, RemoteClient: testRemoteClient}, ""},
		{"supplied_id_without_provider_is_rejected", dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{ID: "a@b.c"}, RemoteClient: testRemoteClient}, "authAccount"},
		{"supplied_id_with_spaces_is_rejected", dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", ID: " a@b.c"}, RemoteClient: testRemoteClient}, "authAccount"},
		{"bad_remote_client_is_rejected", dto4auth.DataToCreateUser{}, "invalid remote client"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUserToCreate(tt.in)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAuthAccountFromToken(t *testing.T) {
	provider := func(id, email, phone, uid string) *sneatauth.AuthProviderUserInfo {
		return &sneatauth.AuthProviderUserInfo{ProviderID: id, Email: email, PhoneNumber: phone, UID: uid}
	}
	tests := []struct {
		name      string
		providers []*sneatauth.AuthProviderUserInfo
		hint      string
		want      appuser.AccountKey
	}{
		{"no_providers", nil, "", appuser.AccountKey{}},
		{"nil_provider_is_skipped", []*sneatauth.AuthProviderUserInfo{nil}, "", appuser.AccountKey{}},
		{"unknown_provider_is_skipped", []*sneatauth.AuthProviderUserInfo{provider("firebase", "a@b.c", "", "1")}, "", appuser.AccountKey{}},
		{"email_wins_and_is_lowercased", []*sneatauth.AuthProviderUserInfo{provider("google.com", " Jane@Example.com ", "+1", "g1")}, "", appuser.AccountKey{Provider: "google.com", ID: "jane@example.com"}},
		{"phone_when_no_email", []*sneatauth.AuthProviderUserInfo{provider("phone", "", "+353871234567", "u")}, "", appuser.AccountKey{Provider: "phone", ID: "+353871234567"}},
		{"raw_id_when_no_email_or_phone", []*sneatauth.AuthProviderUserInfo{provider("github.com", "", "", "583231")}, "", appuser.AccountKey{Provider: "github.com", ID: "583231"}},
		{"no_identifier_at_all", []*sneatauth.AuthProviderUserInfo{provider("github.com", "", "", "")}, "", appuser.AccountKey{}},
		{"zero_id_is_skipped", []*sneatauth.AuthProviderUserInfo{provider("github.com", "", "", "0")}, "", appuser.AccountKey{}},
		{"id_with_separator_is_skipped", []*sneatauth.AuthProviderUserInfo{provider("custom", "", "", "a:b"), provider("github.com", "", "", "7")}, "", appuser.AccountKey{Provider: "github.com", ID: "7"}},
		{"first_known_provider_without_hint", []*sneatauth.AuthProviderUserInfo{provider("google.com", "g@x.com", "", "1"), provider("github.com", "", "", "7")}, "", appuser.AccountKey{Provider: "google.com", ID: "g@x.com"}},
		{"hinted_provider_preferred", []*sneatauth.AuthProviderUserInfo{provider("google.com", "g@x.com", "", "1"), provider("github.com", "", "", "7")}, "github.com", appuser.AccountKey{Provider: "github.com", ID: "7"}},
		{"unmatched_hint_falls_back", []*sneatauth.AuthProviderUserInfo{provider("google.com", "g@x.com", "", "1")}, "phone", appuser.AccountKey{Provider: "google.com", ID: "g@x.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := authAccountFromToken(&sneatauth.AuthUserInfo{ProviderUserInfo: tt.providers}, tt.hint)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCreateUserRecord_DerivesAuthAccountFromToken(t *testing.T) {
	tokenInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{}, ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{
		{ProviderID: "phone", PhoneNumber: "+353871234567"},
	}}
	tests := []struct {
		name         string
		account      appuser.AccountKey
		wantAccounts []string
	}{
		{"empty_account", appuser.AccountKey{}, []string{"phone::+353871234567"}},
		{"provider_hint_without_id", appuser.AccountKey{Provider: "phone"}, []string{"phone::+353871234567"}},
		{"supplied_account_is_kept", appuser.AccountKey{Provider: "password", ID: "a@b.c"}, []string{"password::a@b.c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := dbo4userus.NewUserEntry("uid-1")
			err := createUserRecord(dto4auth.DataToCreateUser{AuthAccount: tt.account, RemoteClient: testRemoteClient}, user, tokenInfo)
			require.NoError(t, err)
			assert.Equal(t, tt.wantAccounts, user.Data.Accounts)
		})
	}

	t.Run("no_account_derivable_creates_user_without_account", func(t *testing.T) {
		user := dbo4userus.NewUserEntry("uid-1")
		err := createUserRecord(dto4auth.DataToCreateUser{RemoteClient: testRemoteClient}, user, &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{}})
		require.NoError(t, err)
		assert.Empty(t, user.Data.Accounts)
		assert.Equal(t, "Unnamed user", user.Data.Title)
	})
}

func TestPlaceholderUserTitle(t *testing.T) {
	user := func(email string) dbo4userus.UserEntry {
		u := dbo4userus.NewUserEntry("uid-1")
		u.Data.Email = email
		return u
	}
	withTop := func(displayName string, providers ...*sneatauth.AuthProviderUserInfo) *sneatauth.AuthUserInfo {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{DisplayName: displayName}, ProviderUserInfo: providers}
	}
	tests := []struct {
		name string
		user dbo4userus.UserEntry
		info *sneatauth.AuthUserInfo
		want string
	}{
		{"token_display_name_beats_email", user("a@b.c"), withTop(" Ada "), "Ada"},
		{"provider_display_name", user("a@b.c"), withTop("", nil, &sneatauth.AuthProviderUserInfo{DisplayName: "Octo Cat"}), "Octo Cat"},
		{"email_when_no_display_name", user("a@b.c"), withTop(""), "a@b.c"},
		{"no_top_level_token_info", user("a@b.c"), &sneatauth.AuthUserInfo{}, "a@b.c"},
		{"phone_user_gets_a_neutral_title_not_the_number", user(""), withTop("", &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567", UID: "+353871234567"}), "Unnamed user"},
		{"github_user_gets_a_neutral_title_not_the_raw_id", user(""), withTop("", &sneatauth.AuthProviderUserInfo{ProviderID: "github.com", UID: "583231"}), "Unnamed user"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, placeholderUserTitle(tt.user, tt.info))
		})
	}
}

func TestTrustedClientClaims(t *testing.T) {
	jane := &sneatauth.AuthProviderUserInfo{ProviderID: "password", Email: "jane@example.com"}
	token := func(topEmail string, verified bool, providers ...*sneatauth.AuthProviderUserInfo) *sneatauth.AuthUserInfo {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{Email: topEmail}, EmailVerified: verified, ProviderUserInfo: providers}
	}
	tests := []struct {
		name    string
		info    *sneatauth.AuthUserInfo
		claimed dto4auth.DataToCreateUser
		want    dto4auth.DataToCreateUser
	}{
		{
			"matching_email_and_account_kept_with_the_tokens_verified_flag",
			token("Jane@Example.com", true, jane),
			dto4auth.DataToCreateUser{Email: "jane@example.com", EmailIsVerified: false, AuthAccount: appuser.AccountKey{Provider: "password", ID: "jane@example.com"}},
			dto4auth.DataToCreateUser{Email: "Jane@Example.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: "jane@example.com"}},
		},
		{
			"claimed_verified_flag_is_ignored",
			token("jane@example.com", false, jane),
			dto4auth.DataToCreateUser{Email: "jane@example.com", EmailIsVerified: true},
			dto4auth.DataToCreateUser{Email: "jane@example.com", EmailIsVerified: false},
		},
		{
			"foreign_email_and_account_are_dropped_to_a_provider_hint",
			token("jane@example.com", true, jane),
			dto4auth.DataToCreateUser{Email: "victim@example.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: "victim@example.com"}},
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password"}},
		},
		{
			"provider_email_is_kept_unverified_when_the_token_has_no_email",
			token("", false, nil, jane),
			dto4auth.DataToCreateUser{Email: "JANE@example.com", EmailIsVerified: true},
			dto4auth.DataToCreateUser{Email: "jane@example.com", EmailIsVerified: false},
		},
		{
			"unicode_fold_equivalent_email_is_not_the_same_address_long_s",
			token("\u017Fam@x.com", true, &sneatauth.AuthProviderUserInfo{ProviderID: "password", Email: "\u017Fam@x.com"}),
			dto4auth.DataToCreateUser{Email: "sam@x.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: "sam@x.com"}},
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password"}},
		},
		{
			"kelvin_sign_email_gets_the_key_the_token_derivation_gives_never_the_claimed_string",
			token("\u212Aate@x.com", true, &sneatauth.AuthProviderUserInfo{ProviderID: "password", Email: "\u212Aate@x.com"}),
			dto4auth.DataToCreateUser{Email: "kate@x.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: " Kate@X.com "}},
			dto4auth.DataToCreateUser{Email: "\u212Aate@x.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: "kate@x.com"}},
		},
		{
			"account_of_another_provider_is_dropped",
			token("jane@example.com", true, jane),
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "jane@example.com"}},
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "google.com"}},
		},
		{
			"app_scoped_account_is_dropped",
			token("jane@example.com", true, jane),
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", App: "bot", ID: "jane@example.com"}},
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password"}},
		},
		{
			"token_without_top_level_info_trusts_nothing_it_lacks",
			&sneatauth.AuthUserInfo{},
			dto4auth.DataToCreateUser{Email: "jane@example.com", EmailIsVerified: true, AuthAccount: appuser.AccountKey{Provider: "password", ID: "jane@example.com"}},
			dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password"}},
		},
		{
			"other_fields_pass_through",
			token("", false),
			dto4auth.DataToCreateUser{IanaTimezone: "Europe/Dublin", Names: person.NameFields{FirstName: "Ada"}, RemoteClient: testRemoteClient},
			dto4auth.DataToCreateUser{IanaTimezone: "Europe/Dublin", Names: person.NameFields{FirstName: "Ada"}, RemoteClient: testRemoteClient},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, trustedClientClaims(tt.info, tt.claimed))
		})
	}
}

func TestCreateUserRecordsFromClient_AppliesTokenClaimsAndRegistersKnownApp(t *testing.T) {
	previous := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previous })
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{ProviderID: "firebase", UID: uid, Email: "jane@example.com"},
			EmailVerified:        false,
			ProviderUserInfo:     []*sneatauth.AuthProviderUserInfo{{ProviderID: "google.com", Email: "jane@example.com", UID: "g1"}},
		}, nil
	}
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "uid-1")

	params, err := CreateUserRecordsFromClient(ctx, dto4auth.DataToCreateUser{
		AuthAccount:     appuser.AccountKey{Provider: "password", ID: "victim@example.com"},
		Email:           "victim@example.com",
		EmailIsVerified: true,
		RemoteClient:    testRemoteClient,
	}, true, "sneat")

	require.NoError(t, err)
	assert.Equal(t, "uid-1", params.User.ID)
	assert.Equal(t, "jane@example.com", params.User.Data.Email)
	assert.False(t, params.User.Data.EmailVerified)
	assert.Equal(t, []string{"google.com::jane@example.com"}, params.User.Data.Accounts)
	assert.NotContains(t, params.User.Data.Emails, "victim@example.com")
}

func TestCreateUserRecordsFromClient_RejectsUnknownRegistrationApp(t *testing.T) {
	_, err := CreateUserRecordsFromClient(nil, dto4auth.DataToCreateUser{}, false, "caller-chosen-label")
	require.ErrorIs(t, err, ErrUnknownRegistrationApp)
}

func TestUpdateUserRecordWithInitData_TitleAndNames(t *testing.T) {
	newParams := func(title, email string, names *person.NameFields) *dal4userus.UserWorkerParams {
		user := dbo4userus.NewUserEntry("uid-1")
		user.Data.Title, user.Data.Email, user.Data.Names = title, email, names
		return &dal4userus.UserWorkerParams{User: user}
	}
	fieldNames := func(p *dal4userus.UserWorkerParams) []string {
		var names []string
		for _, u := range p.UserUpdates {
			names = append(names, u.FieldName())
		}
		return names
	}
	names := person.NameFields{FirstName: "Ada", LastName: "Lovelace"}

	t.Run("names_are_written_to_the_names_field_and_replace_the_unnamed_placeholder_title", func(t *testing.T) {
		p := newParams("Unnamed user", "", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names", "title"}, fieldNames(p))
		assert.Equal(t, "Ada Lovelace", p.User.Data.Names.FullName)
	})
	t.Run("title_equal_to_email_is_still_replaced", func(t *testing.T) {
		p := newParams("a@b.c", "a@b.c", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names", "title"}, fieldNames(p))
	})
	t.Run("deliberate_title_is_kept_even_when_the_user_had_no_names", func(t *testing.T) {
		p := newParams("My Title", "a@b.c", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names"}, fieldNames(p))
		assert.Equal(t, "My Title", p.User.Data.Title)
	})
	t.Run("no_title_nothing_to_clear", func(t *testing.T) {
		p := newParams("", "", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names"}, fieldNames(p))
	})
}
