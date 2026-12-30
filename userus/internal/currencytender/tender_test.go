package currencytender

import (
	"testing"
	"time"

	"github.com/crediterra/money"
	"github.com/stretchr/testify/require"
)

func TestTenderTransitions(t *testing.T) {
	for _, test := range []struct {
		region, date   string
		suggested      money.CurrencyCode
		former         money.CurrencyCode
		formerIsTender bool
	}{
		{region: "HR", date: "2022-12-31", suggested: "HRK", former: "HRK", formerIsTender: true},
		{region: "HR", date: "2023-01-01", suggested: "EUR", former: "HRK", formerIsTender: true},
		{region: "HR", date: "2023-01-14", suggested: "EUR", former: "HRK", formerIsTender: true},
		{region: "HR", date: "2023-01-15", suggested: "EUR", former: "HRK"},
		{region: "BG", date: "2025-12-31", suggested: "BGN", former: "BGN", formerIsTender: true},
		{region: "BG", date: "2026-01-01", suggested: "EUR", former: "BGN", formerIsTender: true},
		{region: "BG", date: "2026-01-31", suggested: "EUR", former: "BGN", formerIsTender: true},
		{region: "BG", date: "2026-02-01", suggested: "EUR", former: "BGN"},
		{region: "SL", date: "2026-12-30", suggested: "SLE", former: "SLL"},
		{region: "VE", date: "2026-12-30", suggested: "VES", former: "VEF"},
		{region: "VE", date: "2026-12-30", suggested: "VES", former: "VED"},
	} {
		t.Run(test.region+"/"+test.date+"/"+string(test.former), func(t *testing.T) {
			at, err := time.Parse(time.DateOnly, test.date)
			require.NoError(t, err)
			require.Equal(t, test.suggested, ForRegion(test.region, at))
			require.True(t, IsActive(test.suggested, at))
			require.Equal(t, test.formerIsTender, IsActive(test.former, at))
		})
	}
}

func TestTenderWithoutUsableCurrency(t *testing.T) {
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	require.Empty(t, ForRegion("AQ", at))
	require.False(t, IsActive("XXX", at))
	require.False(t, IsActive("ABC", at))
}

func TestParseTableRejectsCorruptEmbeddedData(t *testing.T) {
	require.Panics(t, func() { parseTable([]byte("{")) })
}
