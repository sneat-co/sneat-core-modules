package emailing

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/facade"
)

// EmailClientProvider resolves the email client for an operation.
type EmailClientProvider func(context.Context) (emails.Client, error)

// DelaySendEmailFunc queues a persisted email for asynchronous delivery.
type DelaySendEmailFunc func(context.Context, string) error

// Service provides email operations with explicit dependencies.
type Service struct {
	db                  dal.DB
	emailClientProvider EmailClientProvider
	delaySendEmail      DelaySendEmailFunc
	now                 func() time.Time
}

// ServiceOption customizes a Service dependency.
type ServiceOption func(*Service)

// WithDelaySendEmail injects the delayed-send scheduler used after persisting an email.
func WithDelaySendEmail(delay DelaySendEmailFunc) ServiceOption {
	if delay == nil {
		panic("emailing.WithDelaySendEmail: nil delay function")
	}
	return func(service *Service) {
		service.delaySendEmail = delay
	}
}

// WithNow injects the clock used when recording delivery timestamps.
func WithNow(now func() time.Time) ServiceOption {
	if now == nil {
		panic("emailing.WithNow: nil clock")
	}
	return func(service *Service) {
		service.now = now
	}
}

// NewService creates an email service with explicit database and client-provider dependencies.
func NewService(db dal.DB, emailClientProvider EmailClientProvider, options ...ServiceOption) *Service {
	if db == nil {
		panic("emailing.NewService: nil DB")
	}
	if emailClientProvider == nil {
		panic("emailing.NewService: nil email client provider")
	}
	service := &Service{
		db:                  db,
		emailClientProvider: emailClientProvider,
		delaySendEmail:      DelaySendEmail,
		now:                 time.Now,
	}
	for _, option := range options {
		if option == nil {
			panic("emailing.NewService: nil option")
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
	return NewService(db, GetEmailClient), nil
}

type emailClientProviderContextKey struct{}

var ErrEmailClientNotInitialized = errors.New("email client is not initialized")

var (
	defaultEmailClientProviderMu sync.RWMutex
	defaultEmailClientProvider   EmailClientProvider = uninitializedEmailClientProvider
)

// GetEmailClient returns a context-scoped client when present, otherwise it uses
// the application provider configured at startup.
func GetEmailClient(ctx context.Context) (emails.Client, error) {
	if provider, ok := ctx.Value(emailClientProviderContextKey{}).(EmailClientProvider); ok {
		return provider(ctx)
	}
	defaultEmailClientProviderMu.RLock()
	provider := defaultEmailClientProvider
	defaultEmailClientProviderMu.RUnlock()
	return provider(ctx)
}

// WithEmailClient returns a child context with an isolated email client override.
func WithEmailClient(ctx context.Context, client emails.Client) context.Context {
	if client == nil {
		panic("emailing.WithEmailClient: nil client")
	}
	return WithEmailClientProvider(ctx, func(context.Context) (emails.Client, error) {
		return client, nil
	})
}

// WithEmailClientProvider returns a child context with an isolated provider override.
func WithEmailClientProvider(ctx context.Context, provider EmailClientProvider) context.Context {
	if ctx == nil {
		panic("emailing.WithEmailClientProvider: nil context")
	}
	if provider == nil {
		panic("emailing.WithEmailClientProvider: nil provider")
	}
	return context.WithValue(ctx, emailClientProviderContextKey{}, provider)
}

// SetDefaultEmailClientProvider configures the application-wide startup provider.
// Tests should prefer WithEmailClient or explicit Service construction.
func SetDefaultEmailClientProvider(provider EmailClientProvider) {
	if provider == nil {
		panic("emailing.SetDefaultEmailClientProvider: nil provider")
	}
	defaultEmailClientProviderMu.Lock()
	defaultEmailClientProvider = provider
	defaultEmailClientProviderMu.Unlock()
}

func uninitializedEmailClientProvider(context.Context) (emails.Client, error) {
	return nil, ErrEmailClientNotInitialized
}
