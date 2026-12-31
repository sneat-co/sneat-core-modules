// Package currencytender provides date-effective ISO tender from embedded Unicode CLDR data.
package currencytender

import (
	_ "embed"
	"encoding/json"
	"time"

	"github.com/crediterra/money"
)

//go:embed currencyData.json
var cldrData []byte

var currentTable = parseTable(cldrData)

type period struct {
	From   string `json:"_from"`
	To     string `json:"_to"`
	Tender string `json:"_tender"`
}

func (p period) contains(day string) bool {
	// CLDR date-only intervals include both endpoint days.
	return day >= p.From && (p.To == "" || day <= p.To)
}

type currencyPeriod struct {
	code money.CurrencyCode
	period
}

type table struct {
	byRegion map[string][]currencyPeriod
	byCode   map[money.CurrencyCode][]period
}

func parseTable(data []byte) table {
	var cldr struct {
		Supplemental struct {
			CurrencyData struct {
				Region map[string][]map[money.CurrencyCode]period
			}
		}
	}
	if err := json.Unmarshal(data, &cldr); err != nil {
		panic(err)
	}
	index := table{
		byRegion: make(map[string][]currencyPeriod),
		byCode:   make(map[money.CurrencyCode][]period),
	}
	for region, definitions := range cldr.Supplemental.CurrencyData.Region {
		for _, definition := range definitions {
			for code, p := range definition {
				if p.Tender != "false" && money.IsKnownCurrency(code) {
					index.byRegion[region] = append(index.byRegion[region], currencyPeriod{code: code, period: p})
					index.byCode[code] = append(index.byCode[code], p)
				}
			}
		}
	}
	return index
}

// ForRegion returns the primary supported tender for the UTC reference day.
// CLDR orders a region's currencies by preference when tender dates overlap.
func ForRegion(region string, at time.Time) money.CurrencyCode {
	day := at.UTC().Format(time.DateOnly)
	for _, p := range currentTable.byRegion[region] {
		if p.contains(day) {
			return p.code
		}
	}
	return ""
}

// IsActive reports whether a supported code is tender in any region on the UTC reference day.
func IsActive(code money.CurrencyCode, at time.Time) bool {
	day := at.UTC().Format(time.DateOnly)
	for _, p := range currentTable.byCode[code] {
		if p.contains(day) {
			return true
		}
	}
	return false
}
