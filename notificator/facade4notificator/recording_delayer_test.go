package facade4notificator

import (
	"context"
	"sync"

	"github.com/strongo/delaying"
)

// recordingDelayer records queued work instead of touching a task queue.
type recordingDelayer struct {
	ID_ string
	Err error

	mu         sync.Mutex
	works      [][]any
	worksMulti [][][]any
}

var _ delaying.Delayer = (*recordingDelayer)(nil)

func (d *recordingDelayer) ID() string {
	if d.ID_ == "" {
		return "stub"
	}
	return d.ID_
}

func (d *recordingDelayer) Implementation() any { return d }

func (d *recordingDelayer) EnqueueWork(_ context.Context, _ delaying.Params, args ...any) error {
	d.mu.Lock()
	d.works = append(d.works, args)
	d.mu.Unlock()
	return d.Err
}

func (d *recordingDelayer) EnqueueWorkMulti(_ context.Context, _ delaying.Params, args ...[]any) error {
	d.mu.Lock()
	d.worksMulti = append(d.worksMulti, args)
	d.mu.Unlock()
	return d.Err
}

func (d *recordingDelayer) Calls() [][]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([][]any, len(d.works))
	copy(out, d.works)
	return out
}

func (d *recordingDelayer) MultiCalls() [][][]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([][][]any, len(d.worksMulti))
	copy(out, d.worksMulti)
	return out
}
