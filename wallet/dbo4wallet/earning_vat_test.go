package dbo4wallet

import (
	"math"
	"testing"
)

func TestVatAmount(t *testing.T) {
	cases := []struct {
		amount  int
		percent string
		want    int
	}{
		{4000, "23", 920},
		{2, "23", 0}, // 0.46 rounds down
		{3, "23", 1}, // 0.69 rounds up
		{4000, "13.55", 542},
		{4000, "13.5", 540},
		{4000, "", 0},
		{4000, "0", 0},
		{4000, "0.00", 0},
		{4000, "100", 4000},
		{4000, "100.00", 4000},
		{1, "50", 1},    // 0.5 rounds half up
		{1, "49.99", 0}, // 0.4999
		{4000, "0.01", 0},
		{5000, "0.01", 1}, // 0.5 half up
		{0, "23", 0},
		{-5, "23", 0},
		{math.MaxInt, "100", math.MaxInt},
	}
	for _, c := range cases {
		got, err := VatAmount(c.amount, c.percent)
		if err != nil || got != c.want {
			t.Errorf("VatAmount(%d,%q)=%d,%v want %d", c.amount, c.percent, got, err, c.want)
		}
	}
}

func TestValidateVatPercent_Refusals(t *testing.T) {
	for _, bad := range []string{
		"-1", "-0", "+5", "23.001", "100.01", "101", "1e2", "1,000", "13,5", "1000", "0001",
		"07", ".5", "5.", " 5", "5 ", "abc", "NaN", "Inf", "23%", "5.5.5", "9999999999999999999999",
	} {
		if err := ValidateVatPercent(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
		if _, err := VatAmount(100, bad); err == nil {
			t.Errorf("VatAmount must refuse %q", bad)
		}
	}
	for _, ok := range []string{"", "0", "23", "13.5", "13.55", "100", "100.0", "0.01", "99.99"} {
		if err := ValidateVatPercent(ok); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
	}
}

func TestEarningDbo_Credit_Legacy(t *testing.T) {
	e := validServiceEarning() // neither VAT field: unconfirmed
	if e.Credit() != e.Amount {
		t.Fatalf("legacy credit = %d, want %d", e.Credit(), e.Amount)
	}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	e.VatPercent, e.VatMinor = "23", 1840
	if e.Credit() != 9840 {
		t.Fatalf("credit = %d", e.Credit())
	}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEarningDbo_Validate_Vat(t *testing.T) {
	e := validServiceEarning()
	e.VatPercent = "23"
	e.VatMinor = 5 // wrong
	if err := e.Validate(); err == nil {
		t.Fatal("inconsistent vatMinor must be refused")
	}
	e.VatPercent, e.VatMinor = "", 5
	if err := e.Validate(); err == nil {
		t.Fatal("vatMinor without a rate must be refused")
	}
	e.VatPercent, e.VatMinor = "1e2", 0
	if err := e.Validate(); err == nil {
		t.Fatal("bad rate must be refused")
	}
	e.Amount, e.VatPercent, e.VatMinor = math.MaxInt, "100", math.MaxInt
	e.Kind = EarningKindService
	if err := e.Validate(); err == nil {
		t.Fatal("credit overflow must be refused")
	}
}

func TestEarningDbo_SameFact_IgnoresVat(t *testing.T) {
	a := validServiceEarning()
	b := validServiceEarning()
	b.VatPercent, b.VatMinor = "23", 1840
	if !a.SameFact(b) || !b.SameFact(a) {
		t.Fatal("VAT is not part of the reported fact")
	}
}

func TestCanonicalVatPercent(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "0": "0", "0.0": "0", "0.00": "0", "23": "23", "23.0": "23", "23.00": "23",
		"13.5": "13.5", "13.50": "13.5", "13.55": "13.55", "0.05": "0.05", "100.00": "100",
	} {
		got, err := CanonicalVatPercent(in)
		if err != nil || got != want {
			t.Errorf("CanonicalVatPercent(%q)=%q,%v want %q", in, got, err, want)
		}
	}
	if _, err := CanonicalVatPercent("100.01"); err == nil {
		t.Fatal("must refuse")
	}
}

func TestEarningDbo_ValidateVat(t *testing.T) {
	e := validServiceEarning()
	if err := e.ValidateVat(); err != nil {
		t.Fatal(err)
	}
	e.VatMinor = 1
	if err := e.ValidateVat(); err == nil {
		t.Fatal("must refuse")
	}
}

func TestVatFor(t *testing.T) {
	c, v, err := VatFor(4000, "23.00")
	if err != nil || c != "23" || v != 920 {
		t.Fatalf("%q %d %v", c, v, err)
	}
	if _, _, err = VatFor(4000, "x"); err == nil {
		t.Fatal("must refuse")
	}
}
