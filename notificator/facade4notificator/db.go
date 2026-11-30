package facade4notificator

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
)

// Service provides notification operations backed by an explicitly supplied DB.
// A Service is safe to use concurrently when its DB implementation is safe to use
// concurrently.
type Service struct {
	db dal.DB
}

// NewService creates a notification facade backed by db.
func NewService(db dal.DB) *Service {
	if db == nil {
		panic("facade4notificator.NewService: nil DB")
	}
	return &Service{db: db}
}

func serviceFromContext(ctx context.Context) (*Service, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	return NewService(db), nil
}
