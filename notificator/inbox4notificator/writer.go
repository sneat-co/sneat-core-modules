package inbox4notificator

import (
	"context"

	"github.com/sneat-co/sneat-go-core/facade"
)

// DefaultWriter is the production InboxWriter: it resolves the shared Sneat DB
// from context at send time (via facade.GetSneatDB) and delegates to SaveItem.
// It carries no state, so it is safe to construct once at startup and reuse.
//
// It satisfies channels4notificator.InboxWriter structurally (Save with the same
// signature); the interface lives in channels4notificator to keep the dependency
// direction channels4notificator → inbox4notificator (no import cycle).
type DefaultWriter struct{}

var getSneatDB = facade.GetSneatDB

// Save resolves the DB from ctx and idempotently persists the inbox item.
func (DefaultWriter) Save(ctx context.Context, item InboxItem) (id string, err error) {
	db, err := getSneatDB(ctx)
	if err != nil {
		return "", err
	}
	return SaveItem(ctx, db, item)
}
