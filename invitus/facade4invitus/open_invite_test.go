package facade4invitus_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestOpenInvite(t *testing.T) {
	facade4invitus.FreshTries(t)
	db := doorDB(t)
	kinds := otherKinds(time.Now().UTC())
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []record.Record{
			facade4invitus.NewMassInviteEntryWithDbo("K7M4PXQ27", kinds["K7M4PXQ27"]).Record,
			facade4invitus.NewMassInviteEntryWithDbo("K7M4PXQ29", kinds["K7M4PXQ29"]).Record,
		})
	}); err != nil {
		t.Fatal(err)
	}
	ann := facade.NewContextWithUserID(context.Background(), "ann")
	open := func(ctx context.Context, code, pin string) (facade4invitus.InviteEntry, error) {
		return facade4invitus.OpenInvite(ctx, db, code, pin, func(v dbo4invitus.InviteDbo) bool { return v.TargetType == "commitment" })
	}
	if invite, err := open(ann, "K7M4PXQ27", "1234"); err != nil || invite.ID != "K7M4PXQ27" {
		t.Fatalf("%+v, %v", invite, err)
	}
	if invite, err := open(ann, "K7M4PXQ27", "1235"); !errors.Is(err, facade4invitus.ErrInvitePinDoesNotMatch) || invite.Data != nil {
		t.Fatalf("%+v, %v", invite, err)
	}
	_, missing := open(ann, freeCode, "1234")
	if _, other := open(ann, "K7M4PXQ29", "1234"); !record.IsNotFound(other) || fmt.Sprint(other) != fmt.Sprint(missing) {
		t.Fatalf("%v, %v", other, missing)
	}
	for i := range tries4invitus.WrongPerCaller - 3 {
		_, _ = open(ann, fmt.Sprint("2222223", 20+i), "1234")
	}
	var limited *tries4invitus.LimitedError
	if _, err := open(ann, "K7M4PXQ27", "1234"); !errors.As(err, &limited) {
		t.Fatalf("no limit: %v", err)
	}
	if _, err := open(tries4invitus.WithCaller(context.Background(), "telegram 7"), "K7M4PXQ27", "1234"); err != nil {
		t.Fatalf("another person: %v", err)
	}
}
