package facade4invitus

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestNewService_ParallelDBIsolation(t *testing.T) {
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := sneatcoretesting.NewMemoryDB()
			service := NewService(db)
			if service.db != db {
				t.Fatal("service did not retain its explicit DB")
			}
		})
	}
}

func TestServiceContext_PinsCompatibilityCallsToServiceDB(t *testing.T) {
	t.Parallel()
	serviceDB := sneatcoretesting.NewMemoryDB()
	contextDB := sneatcoretesting.NewMemoryDB()
	service := NewService(serviceDB)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), contextDB), "user1")
	got, err := facade.GetSneatDB(service.context(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if got != serviceDB {
		t.Fatal("service compatibility context did not use the service DB")
	}
}
