package facade4auth

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Issue #401: the ageGroup a client sends at init reaches the user record.

func TestValidateUserToCreate_AgeGroup(t *testing.T) {
	valid := dto4auth.DataToCreateUser{RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	for _, g := range append([]string{""}, dbmodels.AgeGroups...) {
		v := valid
		v.AgeGroup = g
		assert.NoError(t, validateUserToCreate(v), "ageGroup %q", g)
	}
	v := valid
	v.AgeGroup = "not-an-age-group-xyz"
	err := validateUserToCreate(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ageGroup")
	assert.NotContains(t, err.Error(), "not-an-age-group-xyz", "the refused value must not be echoed")
}

func TestCreateUserRecord_AgeGroup(t *testing.T) {
	userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{Email: "ada@example.com"}}
	create := func(ageGroup string) string {
		user := dbo4userus.NewUserEntry("uid-1")
		require.NoError(t, createUserRecord(dto4auth.DataToCreateUser{
			AgeGroup:     ageGroup,
			RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}, user, userInfo))
		return user.Data.AgeGroup
	}
	assert.Equal(t, "adult", create("adult"))
	assert.Equal(t, "unknown", create(""), "no ageGroup given keeps the placeholder")
}

func TestUpdateUserRecordWithInitData_AgeGroup(t *testing.T) {
	run := func(existing, sent string) (*dal4userus.UserWorkerParams, error) {
		user := dbo4userus.NewUserEntry("uid-1")
		user.Data.AgeGroup = existing
		p := &dal4userus.UserWorkerParams{User: user}
		return p, updateUserRecordWithInitData(dto4auth.DataToCreateUser{AgeGroup: sent}, p)
	}
	ageGroupUpdates := func(p *dal4userus.UserWorkerParams) (values []any) {
		for _, u := range p.UserUpdates {
			if u.FieldName() == "ageGroup" {
				values = append(values, u.Value())
			}
		}
		return
	}

	t.Run("sets_an_unknown_ageGroup", func(t *testing.T) {
		p, err := run("unknown", "adult")
		require.NoError(t, err)
		assert.Equal(t, "adult", p.User.Data.AgeGroup)
		assert.Equal(t, []any{"adult"}, ageGroupUpdates(p))
		assert.True(t, p.User.Record.HasChanged())
	})
	t.Run("keeps_a_known_ageGroup", func(t *testing.T) {
		p, err := run("child", "adult")
		require.NoError(t, err)
		assert.Equal(t, "child", p.User.Data.AgeGroup)
		assert.Empty(t, ageGroupUpdates(p))
		assert.False(t, p.User.Record.HasChanged())
	})
	t.Run("no_ageGroup_sent_changes_nothing", func(t *testing.T) {
		p, err := run("unknown", "")
		require.NoError(t, err)
		assert.Equal(t, "unknown", p.User.Data.AgeGroup)
		assert.Empty(t, ageGroupUpdates(p))
	})
	t.Run("unknown_sent_writes_nothing", func(t *testing.T) {
		p, err := run("unknown", "unknown")
		require.NoError(t, err)
		assert.Empty(t, ageGroupUpdates(p))
		assert.False(t, p.User.Record.HasChanged())
	})
}

// The ageGroup check runs first in the tx worker, before the app check and before any state is read: a bad
// ageGroup is a bad request even when the app is unknown too, and nothing is written.
func TestCreateUserRecordsTxWorkerForApp_AgeGroupCheckedBeforeApp(t *testing.T) {
	params := CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: dbo4userus.NewUserEntry("uid-1")}}
	userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{Email: "ada@example.com"}}
	userToCreate := dto4auth.DataToCreateUser{
		AgeGroup:     "not-an-age-group-xyz",
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	err := CreateUserRecordsTxWorkerForApp(context.Background(), nil, userInfo, userToCreate, &params, false, "not-a-registered-app")
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrBadRequest)
	assert.NotErrorIs(t, err, ErrUnknownRegistrationApp)
	assert.Contains(t, err.Error(), "ageGroup")
	assert.NotContains(t, err.Error(), "not-an-age-group-xyz", "the refused value must not be echoed")
	assert.Empty(t, params.UserUpdates)
}
