package botcharges

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestChargeDbo_Validate(t *testing.T) {
	for _, tc := range []struct {
		charge  ChargeDbo
		wantErr bool
	}{
		{charge: ChargeDbo{}, wantErr: true},
		{charge: ChargeDbo{Currency: "EUR"}, wantErr: true},
		{charge: ChargeDbo{Currency: "EUR", TotalAmount: 100}, wantErr: true},
		{charge: ChargeDbo{Currency: "EUR", TotalAmount: 100, MessengerChargeID: "mc1"}, wantErr: true},
		{charge: ChargeDbo{Currency: "EUR", TotalAmount: 100, MessengerChargeID: "mc1", UserID: "u1"}, wantErr: false},
		{charge: ChargeDbo{Currency: "EUR", TotalAmount: 100, ProviderChargeID: "pc1", UserID: "u1"}, wantErr: false},
	} {
		err := tc.charge.Validate()
		if (err != nil) != tc.wantErr {
			t.Fatalf("ChargeDbo%+v.Validate() err = %v, wantErr %v", tc.charge, err, tc.wantErr)
		}
	}
}

func TestSaveAndIsProcessedCharge(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	charge1 := &ChargeDbo{
		Currency:         "EUR",
		TotalAmount:      100,
		ProviderChargeID: "prov1",
		UserID:           "u1",
	}

	// Not processed yet
	err := db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		exists, err := IsProcessedCharge(c, tx, "tg", "bot1", "prov1")
		if err != nil {
			return err
		}
		if exists {
			t.Fatal("expected charge not to be processed yet")
		}

		if err := SaveCharge(c, tx, "tg", "bot1", charge1); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Now processed
	err = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		exists, err := IsProcessedCharge(c, tx, "tg", "bot1", "prov1")
		if err != nil {
			return err
		}
		if !exists {
			t.Fatal("expected charge to be processed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Test fallback to MessengerChargeID
	charge2 := &ChargeDbo{
		Currency:          "XTR",
		TotalAmount:       50,
		MessengerChargeID: "msg1",
		UserID:            "u2",
	}
	err = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return SaveCharge(c, tx, "tg", "bot1", charge2)
	})
	if err != nil {
		t.Fatal(err)
	}

	err = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		exists, err := IsProcessedCharge(c, tx, "tg", "bot1", "msg1")
		if err != nil {
			return err
		}
		if !exists {
			t.Fatal("expected messenger charge to be processed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
