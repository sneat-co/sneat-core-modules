package dbo4userus

import (
	"errors"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestAccountContinuityID_MintAndValidate(t *testing.T) {
	id1, err := NewAccountContinuityID()
	require.NoError(t, err)
	id2, err := NewAccountContinuityID()
	require.NoError(t, err)
	assert.NotEqual(t, id1, id2)
	assert.Len(t, id1, AccountContinuityIDLength)
	assert.True(t, IsValidAccountContinuityID(id1))
	require.NoError(t, ValidateAccountContinuityID(id1))

	assert.False(t, IsValidAccountContinuityID(""))
	assert.Error(t, ValidateAccountContinuityID(""))
	assert.Error(t, ValidateAccountContinuityID("short"))
	assert.Error(t, ValidateAccountContinuityID(strings.ToUpper(id1)))
	assert.Error(t, ValidateAccountContinuityID(strings.Repeat("z", AccountContinuityIDLength)))

	prev := readAccountContinuityRandom
	readAccountContinuityRandom = func(_ []byte) (int, error) {
		return 0, errors.New("entropy unavailable")
	}
	t.Cleanup(func() { readAccountContinuityRandom = prev })
	_, err = NewAccountContinuityID()
	require.Error(t, err)
}

func TestAccountContinuityID_UserDboValidate(t *testing.T) {
	u := &UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderUnknown,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Alice"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.Test", RemoteAddr: "127.0.0.1"},
		},
	}
	u.CountryID = with.UnknownCountryID

	// Legacy empty AccountContinuityID remains valid on load.
	require.NoError(t, u.Validate())

	id, err := NewAccountContinuityID()
	require.NoError(t, err)
	u.AccountContinuityID = id
	require.NoError(t, u.Validate())

	u.AccountContinuityID = "corrupt-continuity"
	require.Error(t, u.Validate())
}
