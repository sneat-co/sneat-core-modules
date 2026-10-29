package contract4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
)

func TestNoSpaceData(t *testing.T) {
	cleanup, err := NoSpaceData().PrepareSpaceDataCleanup(context.Background(), nil, SpaceDataCleanupRequest{})
	if err != nil || cleanup == nil || !cleanup.IsEmpty() {
		t.Fatalf("expected an empty cleanup, got %v, %v", cleanup, err)
	}
	if err = cleanup.DeleteSpaceData(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseWhileDataExists(t *testing.T) {
	probe := func(hasData bool, err error) SpaceDataProbe {
		return func(context.Context, dal.ReadwriteTransaction, SpaceDataCleanupRequest) (bool, error) {
			return hasData, err
		}
	}
	ctx := context.Background()

	cleanup, err := RefuseWhileDataExists(probe(true, nil)).PrepareSpaceDataCleanup(ctx, nil, SpaceDataCleanupRequest{})
	if err != nil || cleanup.IsEmpty() {
		t.Fatalf("data present must not be empty: %v %v", cleanup, err)
	}
	if err = cleanup.DeleteSpaceData(ctx, nil); err != nil {
		t.Fatal(err)
	}

	cleanup, err = RefuseWhileDataExists(probe(false, nil)).PrepareSpaceDataCleanup(ctx, nil, SpaceDataCleanupRequest{})
	if err != nil || !cleanup.IsEmpty() {
		t.Fatalf("no data must be empty: %v %v", cleanup, err)
	}

	injected := errors.New("probe failed")
	if _, err = RefuseWhileDataExists(probe(false, injected)).PrepareSpaceDataCleanup(ctx, nil, SpaceDataCleanupRequest{}); !errors.Is(err, injected) {
		t.Fatalf("expected probe error, got %v", err)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on nil probe")
		}
	}()
	RefuseWhileDataExists(nil)
}
