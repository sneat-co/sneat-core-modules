package facade4auth

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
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
		assert.Equal(t, "uid-1", user.Data.Title)
	})
}

func TestPlaceholderUserTitle(t *testing.T) {
	user := func(email string) dbo4userus.UserEntry {
		u := dbo4userus.NewUserEntry("uid-1")
		u.Data.Email = email
		return u
	}
	info := func(providers ...*sneatauth.AuthProviderUserInfo) *sneatauth.AuthUserInfo {
		return &sneatauth.AuthUserInfo{ProviderUserInfo: providers}
	}
	tests := []struct {
		name    string
		user    dbo4userus.UserEntry
		info    *sneatauth.AuthUserInfo
		account appuser.AccountKey
		want    string
	}{
		{"email_first", user("a@b.c"), info(&sneatauth.AuthProviderUserInfo{DisplayName: "Ada"}), appuser.AccountKey{ID: "acc"}, "a@b.c"},
		{"provider_display_name", user(""), info(&sneatauth.AuthProviderUserInfo{DisplayName: " Ada ", PhoneNumber: "+1"}), appuser.AccountKey{ID: "acc"}, "Ada"},
		{"provider_phone", user(""), info(nil, &sneatauth.AuthProviderUserInfo{PhoneNumber: "+353871234567"}), appuser.AccountKey{ID: "acc"}, "+353871234567"},
		{"account_id", user(""), info(), appuser.AccountKey{ID: "583231"}, "583231"},
		{"user_id_last_resort", user(""), info(), appuser.AccountKey{}, "uid-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, placeholderUserTitle(tt.user, tt.info, tt.account))
		})
	}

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

	t.Run("names_are_written_to_the_names_field_and_replace_a_phone_placeholder_title", func(t *testing.T) {
		p := newParams("+353871234567", "", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names", "title"}, fieldNames(p))
		assert.Equal(t, "Ada Lovelace", p.User.Data.Names.FullName)
	})
	t.Run("title_equal_to_email_is_still_replaced", func(t *testing.T) {
		p := newParams("a@b.c", "a@b.c", nil)
		require.NoError(t, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Names: names}, p))
		assert.Equal(t, []string{"names", "title"}, fieldNames(p))
	})
	t.Run("deliberate_title_is_kept_when_user_already_had_names", func(t *testing.T) {
		p := newParams("My Title", "a@b.c", &person.NameFields{FirstName: "Old"})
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
