package facade4auth

import (
	"context"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Issue #392: the gender a client sends at init reaches the user record.

func TestValidateUserToCreate_Gender(t *testing.T) {
	valid := dto4auth.DataToCreateUser{RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	for _, g := range append([]string{""}, dbmodels.Genders...) {
		v := valid
		v.Gender = g
		assert.NoError(t, validateUserToCreate(v), "gender %q", g)
	}
	v := valid
	v.Gender = "not-a-gender-xyz"
	err := validateUserToCreate(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gender")
	assert.NotContains(t, err.Error(), "not-a-gender-xyz", "the refused value must not be echoed")
}

func TestCreateUserRecord_Gender(t *testing.T) {
	userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{Email: "ada@example.com"}}
	create := func(gender string) string {
		user := dbo4userus.NewUserEntry("uid-1")
		require.NoError(t, createUserRecord(dto4auth.DataToCreateUser{
			Gender:       gender,
			RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}, user, userInfo))
		return user.Data.Gender
	}
	assert.Equal(t, "female", create("female"))
	assert.Equal(t, "unknown", create(""), "no gender given keeps the placeholder")
}

func TestUpdateUserRecordWithInitData_Gender(t *testing.T) {
	run := func(existing, sent string) (*dal4userus.UserWorkerParams, error) {
		user := dbo4userus.NewUserEntry("uid-1")
		user.Data.Gender = existing
		p := &dal4userus.UserWorkerParams{User: user}
		return p, updateUserRecordWithInitData(dto4auth.DataToCreateUser{Gender: sent}, p)
	}
	genderUpdates := func(p *dal4userus.UserWorkerParams) (values []any) {
		for _, u := range p.UserUpdates {
			if u.FieldName() == "gender" {
				values = append(values, u.Value())
			}
		}
		return
	}

	t.Run("sets_an_unknown_gender", func(t *testing.T) {
		p, err := run("unknown", "female")
		require.NoError(t, err)
		assert.Equal(t, "female", p.User.Data.Gender)
		assert.Equal(t, []any{"female"}, genderUpdates(p))
		assert.True(t, p.User.Record.HasChanged())
	})
	t.Run("keeps_a_known_gender", func(t *testing.T) {
		p, err := run("male", "female")
		require.NoError(t, err)
		assert.Equal(t, "male", p.User.Data.Gender)
		assert.Empty(t, genderUpdates(p))
		assert.False(t, p.User.Record.HasChanged())
	})
	t.Run("no_gender_sent_changes_nothing", func(t *testing.T) {
		p, err := run("unknown", "")
		require.NoError(t, err)
		assert.Equal(t, "unknown", p.User.Data.Gender)
		assert.Empty(t, genderUpdates(p))
	})
	t.Run("unknown_sent_writes_nothing", func(t *testing.T) {
		p, err := run("unknown", "unknown")
		require.NoError(t, err)
		assert.Empty(t, genderUpdates(p))
		assert.False(t, p.User.Record.HasChanged())
	})
}

// A host that calls the tx worker with a user entry that has no ID gets an error, not an app-less
// registration event under an empty user ID.
func TestCreateUserRecordsTxWorkerForApp_NoUserID(t *testing.T) {
	user := dbo4userus.NewUserEntry("")
	user.Record.SetError(record.ErrRecordNotFound) // loaded and not found: a new user
	params := CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: user}}
	userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{Email: "ada@example.com"}}
	userToCreate := dto4auth.DataToCreateUser{
		Gender:       "female",
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	err := CreateUserRecordsTxWorkerForApp(context.Background(), nil, userInfo, userToCreate, &params, false, "")
	require.EqualError(t, err, "registration event has no verified user ID")
}
