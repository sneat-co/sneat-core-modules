package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
)

// Service exposes invite operations with an explicit database dependency.
// Top-level functions remain as compatibility boundaries for existing callers.
type Service struct {
	db              dal.DB
	contactusAccess ContactusAccess
	sendInviteEmail SendInviteEmailFunc
	sendInviteSMS   SendInviteSmsFunc
}

// ServiceOption configures an explicit invite service dependency.
type ServiceOption func(*Service)

// WithContactusAccess injects the contact transaction adapter.
func WithContactusAccess(access ContactusAccess) ServiceOption {
	if access == nil {
		panic("facade4invitus.WithContactusAccess: nil access")
	}
	return func(service *Service) { service.contactusAccess = access }
}

// WithSendInviteEmail injects invite email delivery.
func WithSendInviteEmail(send SendInviteEmailFunc) ServiceOption {
	if send == nil {
		panic("facade4invitus.WithSendInviteEmail: nil sender")
	}
	return func(service *Service) { service.sendInviteEmail = send }
}

// WithSendInviteSMS injects invite SMS delivery.
func WithSendInviteSMS(send SendInviteSmsFunc) ServiceOption {
	if send == nil {
		panic("facade4invitus.WithSendInviteSMS: nil sender")
	}
	return func(service *Service) { service.sendInviteSMS = send }
}

func NewService(db dal.DB, options ...ServiceOption) *Service {
	if db == nil {
		panic("facade4invitus.NewService: nil DB")
	}
	service := &Service{
		db:              db,
		contactusAccess: contactusAccess,
		sendInviteEmail: SendInviteEmail,
		sendInviteSMS:   SendInviteSms,
	}
	for _, option := range options {
		if option == nil {
			panic("facade4invitus.NewService: nil option")
		}
		option(service)
	}
	return service
}

func serviceFromContext(ctx context.Context) (*Service, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	return NewService(db), nil
}

func (s *Service) context(ctx facade.ContextWithUser) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(ctx, s.db), ctx.User().GetUserID())
}
