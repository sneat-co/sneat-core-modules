// Package twilio4notificator is the Twilio implementation of the notificator's
// provider-agnostic SmsProvider seam (channels4notificator.SmsProvider). It is
// the single first SMS provider for the converged notificator, per the owner
// directive ("for now single SMS implementation is Twilio").
//
// It is a THIN adapter over the shared ecosystem Twilio kernel
// github.com/sneat-co/sneat-go-core/twiliosms: that package owns the gotwilio
// client construction, the +8→+7 phone-number fixup, and the permanent-vs-transient
// exception classification, shared with the debtus bot's sms package so there is
// exactly one copy. This adapter only reads the generalized TWILIO_* env config
// and maps the kernel's (response, exception) into the notificator seam's
// (providerMsgID, permanent, err).
package twilio4notificator

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-go-core/twiliosms"
)

// Environment variable names for the generalized Twilio credentials/config. These
// are re-exported from the shared kernel so this package's callers/tests keep a
// stable reference and the names never drift between consumers.
const (
	EnvAccountSID        = twiliosms.EnvAccountSID
	EnvAuthToken         = twiliosms.EnvAuthToken
	EnvFromNumber        = twiliosms.EnvFromNumber
	EnvApplicationSID    = twiliosms.EnvApplicationSID
	EnvStatusCallbackURL = twiliosms.EnvStatusCallbackURL
)

// Provider implements channels4notificator.SmsProvider over the shared twiliosms
// kernel.
type Provider struct {
	creds      twiliosms.Credentials
	httpClient *http.Client

	// newClient builds the Twilio client; a seam for tests. Defaults to a real
	// gotwilio-backed client built from the provider's credentials.
	newClient func() twiliosms.Client
}

// compile-time assertion that Provider satisfies the seam.
var _ channels4notificator.SmsProvider = (*Provider)(nil)

// Config carries the Twilio credentials/config for NewProvider.
type Config struct {
	AccountSID        string
	AuthToken         string
	FromNumber        string
	ApplicationSID    string
	StatusCallbackURL string
	// HTTPClient is optional; when nil gotwilio uses http.DefaultClient.
	HTTPClient *http.Client
}

// NewProvider builds a Twilio Provider from an explicit Config. It never makes a
// network call, so it is safe to construct at startup.
func NewProvider(cfg Config) *Provider {
	p := &Provider{
		creds: twiliosms.Credentials{
			AccountSID:        cfg.AccountSID,
			AuthToken:         cfg.AuthToken,
			FromNumber:        cfg.FromNumber,
			ApplicationSID:    cfg.ApplicationSID,
			StatusCallbackURL: cfg.StatusCallbackURL,
		},
		httpClient: cfg.HTTPClient,
	}
	p.newClient = func() twiliosms.Client {
		return twiliosms.NewClient(p.creds, p.httpClient)
	}
	return p
}

// FromNumber returns the configured sender number (used to build the SmsSender).
func (p *Provider) FromNumber() string { return p.creds.FromNumber }

// ProviderFromEnv builds a Twilio Provider from the generalized TWILIO_* env vars.
// ok is false (and provider nil) when any REQUIRED credential (account SID, auth
// token, from number) is absent — the caller then leaves the SMS channel
// unregistered rather than registering a broken sender. It never panics and never
// makes a network call.
func ProviderFromEnv() (provider *Provider, ok bool) {
	creds, ok := twiliosms.CredentialsFromEnv(os.Getenv)
	if !ok {
		return nil, false
	}
	return NewProvider(Config{
		AccountSID:        creds.AccountSID,
		AuthToken:         creds.AuthToken,
		FromNumber:        creds.FromNumber,
		ApplicationSID:    creds.ApplicationSID,
		StatusCallbackURL: creds.StatusCallbackURL,
	}), true
}

// SendSMS implements channels4notificator.SmsProvider. It delegates the send (and
// the +8→+7 fixup) to the shared twiliosms kernel and maps the outcome to the
// seam's (providerMsgID, permanent, err): a transport error is transient, a Twilio
// exception is classified via twiliosms.IsPermanentException, and success returns
// the message SID. The from argument is the provider's own FromNumber (kept in the
// seam signature) — the actual send uses the credentials' FromNumber.
func (p *Provider) SendSMS(_ context.Context, _, to, text string) (providerMsgID string, permanent bool, err error) {
	client := p.newClient()

	resp, ex, err := twiliosms.Send(client, p.creds, to, text)
	if err != nil {
		// Transport-level error (network / connection). Transient — let Cloud
		// Tasks retry.
		return "", false, fmt.Errorf("twilio send failed: %w", err)
	}
	if ex != nil {
		permanent = twiliosms.IsPermanentException(ex)
		return "", permanent, fmt.Errorf("twilio exception %d: %s", ex.Code, ex.Message)
	}
	if resp == nil {
		// Defensive: no error, no exception, but no response either — treat as
		// transient so the send can be retried.
		return "", false, fmt.Errorf("twilio returned neither a response nor an exception")
	}
	return resp.Sid, false, nil
}
