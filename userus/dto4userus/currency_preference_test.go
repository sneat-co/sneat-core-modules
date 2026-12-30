package dto4userus

import (
	"testing"

	"github.com/crediterra/money"
	"github.com/stretchr/testify/require"
)

func TestSetPrimaryCurrencyValidation(t *testing.T) {
	request := SetPrimaryCurrencyRequest{UserID: "user", ExpectedRevision: "0", Currency: "BRL"}
	require.NoError(t, request.Validate())
	for _, code := range []money.CurrencyCode{"EUR", "SLE", "VES"} {
		valid := request
		valid.Currency = code
		require.NoError(t, valid.Validate(), code)
	}
	for _, code := range []money.CurrencyCode{"", "brl", "XXX", "XAU", "XTS", "XDR", "VEF", "VED", "SLL", "HRK", "BGN", "ABC"} {
		invalid := request
		invalid.Currency = code
		require.Error(t, invalid.Validate(), code)
	}
	for _, revision := range []string{"", "-1", "01", "1.1", "not-a-revision"} {
		invalid := request
		invalid.ExpectedRevision = revision
		require.Error(t, invalid.Validate(), revision)
	}
	request.UserID = ""
	require.Error(t, request.Validate())
}
