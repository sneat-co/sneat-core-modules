package facade4invitus

import (
	"context"
	"time"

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
	spaceMembers    SpaceMembershipAuthorizer
	targetLifecycle TargetLifecycleAuthorizer
	now             func() time.Time
	newInviteID     func() (string, error)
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

// WithSpaceMembershipAuthorizer injects the space-membership boundary used by
// canonical target invitations. The host owns the concrete membership lookup.
func WithSpaceMembershipAuthorizer(authorizer SpaceMembershipAuthorizer) ServiceOption {
	if authorizer == nil {
		panic("facade4invitus.WithSpaceMembershipAuthorizer: nil authorizer")
	}
	return func(service *Service) { service.spaceMembers = authorizer }
}

// WithTargetLifecycleAuthorizer injects target-specific lifecycle validation.
// Invitus invokes it inside the same transaction that creates an invitation or
// records a response.
func WithTargetLifecycleAuthorizer(authorizer TargetLifecycleAuthorizer) ServiceOption {
	if authorizer == nil {
		panic("facade4invitus.WithTargetLifecycleAuthorizer: nil authorizer")
	}
	return func(service *Service) { service.targetLifecycle = authorizer }
}

// WithClock makes mutation timestamps deterministic in tests.
func WithClock(now func() time.Time) ServiceOption {
	if now == nil {
		panic("facade4invitus.WithClock: nil clock")
	}
	return func(service *Service) { service.now = now }
}

// WithInviteIDGenerator replaces the cryptographically random default. It is
// primarily intended for deterministic tests.
func WithInviteIDGenerator(generate func() (string, error)) ServiceOption {
	if generate == nil {
		panic("facade4invitus.WithInviteIDGenerator: nil generator")
	}
	return func(service *Service) { service.newInviteID = generate }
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
		now:             time.Now,
		newInviteID:     newInviteID,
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
