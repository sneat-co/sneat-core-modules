package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
)

// fakeExistsTx is a minimal ReadwriteTransaction that only implements Exists
// (the single method GenerateNewSpaceModuleItemKey calls). Every other method
// would panic via the embedded nil interface, which is fine for these tests.
type fakeExistsTx struct {
	dal.ReadwriteTransaction
	// existsResults is consumed one entry per Exists() call, modelling a
	// sequence of collisions (true) followed by a free key (false).
	existsResults []bool
	calls         int
	err           error
}

type statelessExistsTx struct {
	dal.ReadwriteTransaction
}

func (statelessExistsTx) Exists(context.Context, *record.Key) (bool, error) {
	return false, nil
}

func (f *fakeExistsTx) Exists(context.Context, *record.Key) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	exists := false
	if f.calls < len(f.existsResults) {
		exists = f.existsResults[f.calls]
	}
	f.calls++
	return exists, nil
}

// TestGenerateNewSpaceModuleItemKey_HappyPath is the regression for the bug
// where Exists reports a missing doc as (false, nil) — not a not-found error —
// so the old `if err != nil { if record.IsNotFound(err) … }` form never returned an
// id and always exhausted maxAttempts. A free key must yield a valid id.
func TestGenerateNewSpaceModuleItemKey_HappyPath(t *testing.T) {
	tx := &fakeExistsTx{} // no collisions: every Exists → (false, nil)
	id, key, err := GenerateNewSpaceModuleItemKey(
		context.Background(), tx, "space1", "eventus", "events", 5, 10)
	assert.NoError(t, err)
	assert.Len(t, id, 5)
	assert.NotNil(t, key)
	assert.Equal(t, 1, tx.calls, "should return on the first free key, not loop")
}

// TestGenerateNewSpaceModuleItemKey_RetriesPastCollisions verifies a collision
// on the first attempt is skipped and the next free key is returned.
func TestGenerateNewSpaceModuleItemKey_RetriesPastCollisions(t *testing.T) {
	tx := &fakeExistsTx{existsResults: []bool{true, false}}
	id, _, err := GenerateNewSpaceModuleItemKey(
		context.Background(), tx, "space1", "eventus", "events", 5, 10)
	assert.NoError(t, err)
	assert.Len(t, id, 5)
	assert.Equal(t, 2, tx.calls, "should retry once past the collision")
}

// TestGenerateNewSpaceModuleItemKey_ExhaustsAttempts verifies that when every
// candidate key collides, the generator gives up after maxAttempts.
func TestGenerateNewSpaceModuleItemKey_ExhaustsAttempts(t *testing.T) {
	tx := &fakeExistsTx{existsResults: []bool{true, true, true}}
	_, _, err := GenerateNewSpaceModuleItemKey(
		context.Background(), tx, "space1", "eventus", "events", 5, 3)
	assert.Error(t, err)
	assert.Equal(t, 3, tx.calls)
}

// TestGenerateNewSpaceModuleItemKey_ExistsError verifies a real Exists error is
// propagated rather than swallowed or retried.
func TestGenerateNewSpaceModuleItemKey_ExistsError(t *testing.T) {
	wantErr := errors.New("boom")
	tx := &fakeExistsTx{err: wantErr}
	_, _, err := GenerateNewSpaceModuleItemKey(
		context.Background(), tx, "space1", "eventus", "events", 5, 10)
	assert.ErrorIs(t, err, wantErr)
}

func TestGenerateNewSpaceModuleItemKey_ConcurrentCallsAreRaceSafe(t *testing.T) {
	const (
		workers    = 32
		idsPerTask = 32
		idLength   = 12
	)

	tx := statelessExistsTx{}
	ids := make(chan string, workers*idsPerTask)
	errs := make(chan error, workers)
	var waitGroup sync.WaitGroup
	waitGroup.Add(workers)
	for range workers {
		go func() {
			defer waitGroup.Done()
			for range idsPerTask {
				id, _, err := GenerateNewSpaceModuleItemKey(
					context.Background(), tx, "space1", "eventius", "happenings", idLength, 1,
				)
				if err != nil {
					errs <- err
					return
				}
				ids <- id
			}
		}()
	}
	waitGroup.Wait()
	close(ids)
	close(errs)

	for err := range errs {
		t.Errorf("GenerateNewSpaceModuleItemKey: %v", err)
	}
	seen := make(map[string]struct{}, workers*idsPerTask)
	for id := range ids {
		assert.Len(t, id, idLength)
		if _, duplicate := seen[id]; duplicate {
			t.Errorf("duplicate generated ID: %q", id)
		}
		seen[id] = struct{}{}
	}
	assert.Len(t, seen, workers*idsPerTask)
}

func TestNewSpaceModuleItemID_RejectsNonPositiveLength(t *testing.T) {
	for _, length := range []int{0, -1} {
		if _, err := newSpaceModuleItemID(length); err == nil {
			t.Errorf("newSpaceModuleItemID(%d) error = nil", length)
		}
	}
}

func TestGenerateNewSpaceModuleItemKey(t *testing.T) {
	type args struct {
		ctx         context.Context
		tx          dal.ReadwriteTransaction
		spaceID     coretypes.SpaceID
		moduleID    coretypes.ExtID
		collection  string
		length      int
		maxAttempts int
	}
	tests := []struct {
		name      string
		args      args
		wantId    string
		wantKey   *record.Key
		wantErr   assert.ErrorAssertionFunc
		wantPanic string
	}{
		{
			name:      "tx_nil",
			wantPanic: "tx nil",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.wantPanic != "" {
				assert.Panics(t, func() {
					_, _, _ = GenerateNewSpaceModuleItemKey(tt.args.ctx, tt.args.tx, tt.args.spaceID, tt.args.moduleID, tt.args.collection, tt.args.length, tt.args.maxAttempts)
				})
			} else {
				gotId, gotKey, err := GenerateNewSpaceModuleItemKey(tt.args.ctx, tt.args.tx, tt.args.spaceID, tt.args.moduleID, tt.args.collection, tt.args.length, tt.args.maxAttempts)
				if !tt.wantErr(t, err, fmt.Sprintf("GenerateNewSpaceModuleItemKey(%v, %v, %v, %v, %v, %v, %v)", tt.args.ctx, tt.args.tx, tt.args.spaceID, tt.args.moduleID, tt.args.collection, tt.args.length, tt.args.maxAttempts)) {
					return
				}
				assert.Equalf(t, tt.wantId, gotId, "GenerateNewSpaceModuleItemKey(%v, %v, %v, %v, %v, %v, %v)", tt.args.ctx, tt.args.tx, tt.args.spaceID, tt.args.moduleID, tt.args.collection, tt.args.length, tt.args.maxAttempts)
				assert.Equalf(t, tt.wantKey, gotKey, "GenerateNewSpaceModuleItemKey(%v, %v, %v, %v, %v, %v, %v)", tt.args.ctx, tt.args.tx, tt.args.spaceID, tt.args.moduleID, tt.args.collection, tt.args.length, tt.args.maxAttempts)
			}
		})
	}
}
