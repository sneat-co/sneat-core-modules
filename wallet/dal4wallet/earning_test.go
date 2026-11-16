package dal4wallet

import (
	"testing"

	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

func TestNewEarningEntry_KeyUnderUserWallet(t *testing.T) {
	dbo := new(dbo4wallet.EarningDbo)
	entry := NewEarningEntry("u1", "askstage:ref-77", dbo)
	if entry.ID != "askstage:ref-77" || entry.Data != dbo {
		t.Fatalf("entry = %+v", entry)
	}
	if got := entry.Key.String(); got != "users/u1/ext/wallet/earnings/askstage:ref-77" {
		t.Fatalf("key = %s", got)
	}
	back := NewEarningEntryFromRecord(dalrecord.NewRecordWithData(entry.Key, dbo))
	if back.ID != entry.ID || back.Data != dbo {
		t.Fatalf("from record = %+v", back)
	}
}
