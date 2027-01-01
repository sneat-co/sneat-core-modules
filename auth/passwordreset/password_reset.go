// Copyright 2026 Sneat.app
//
// Package passwordreset provides an app-aware password reset endpoint.
package passwordreset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/extension"
)

const (
	RequestPasswordResetPath   = "/v0/auth/request-password-reset"
	RequestEmailSignInLinkPath = "/v0/auth/request-email-sign-in-link"
	defaultSharedActionURL     = "https://auth.sneat.co/__/auth/action"
	defaultFromEmail           = "noreply@sneat.app"
	maxRequestBodyBytes        = 4096
	maxEmailBytes              = 320
	maxReturnURLBytes          = 2048
)

// Product maps a trusted frontend Origin to its reset-page branding and
// optional Firebase action handler URL. ContinueURL is the fallback return
// destination when a request omits returnUrl.
type Product struct {
	Origin      string
	Brand       string
	ActionURL   string
	ContinueURL string
	// Links gives the product's sign-in links their own limits. Without it they
	// share the limits of all products.
	Links *LinkPolicy
}

// LinkGenerator is normally implemented with Firebase Admin's
// GeneratePasswordResetLinkWithSettings method.
type LinkGenerator interface {
	GeneratePasswordResetLink(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error)
}

// EmailSignInLinkGenerator is normally implemented with Firebase Admin's
// EmailSignInLink method.
type EmailSignInLinkGenerator interface {
	GenerateEmailSignInLink(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error)
}

// Sender delivers the email through the host application's configured email
// provider. Implementations should avoid persisting the message body.
type Sender interface {
	Send(ctx context.Context, email emails.Email) error
}

// SenderFunc adapts a function, including emailing.SendEmail, to Sender.
type SenderFunc func(ctx context.Context, email emails.Email) error

func (f SenderFunc) Send(ctx context.Context, email emails.Email) error { return f(ctx, email) }

// Limiter checks opaque request keys. The service supplies a SHA-256 email
// digest and an optional host-resolved client IP; raw emails are never keys.
type Limiter interface {
	Allow(ctx context.Context, key string) (bool, error)
}

// Outcome is a fixed, non-sensitive observation emitted by Service. It never
// carries request data, provider errors, links, or email message contents.
type Outcome string

const (
	OutcomeAccepted            Outcome = "accepted"
	OutcomeRateLimited         Outcome = "rate_limited"
	OutcomeRateLimitError      Outcome = "rate_limit_error"
	OutcomeLinkGenerationError Outcome = "link_generation_error"
	OutcomeLinkValidationError Outcome = "link_validation_error"
	OutcomeEmailSendError      Outcome = "email_send_error"
)

// Observer receives safe operational outcomes while the endpoint keeps its
// anti-enumeration response unchanged.
type Observer interface {
	Observe(ctx context.Context, outcome Outcome)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(ctx context.Context, outcome Outcome)

func (f ObserverFunc) Observe(ctx context.Context, outcome Outcome) { f(ctx, outcome) }

// Config is the complete dependency and trusted-origin configuration for a
// password reset service.
type Config struct {
	Products        []Product
	SharedActionURL string
	SharedBrand     string
	FromEmail       string
	// TrustedClientIP returns a client IP only when the host has authenticated
	// its forwarding proxy. The service never trusts X-Forwarded-For itself.
	TrustedClientIP          func(*http.Request) string
	LinkGenerator            LinkGenerator
	EmailSignInLinkGenerator EmailSignInLinkGenerator
	Sender                   Sender
	Limiter                  Limiter
	Observer                 Observer
}

type Service struct {
	products                 map[string]Product
	sharedAction             *url.URL
	fromEmail                string
	sharedBrand              string
	trustedClientIP          func(*http.Request) string
	linkGenerator            LinkGenerator
	emailSignInLinkGenerator EmailSignInLinkGenerator
	sender                   Sender
	limiter                  Limiter
	observer                 Observer
}

// NewService validates configuration and supplies safe shared defaults.
func NewService(config Config) (*Service, error) {
	if config.LinkGenerator == nil {
		return nil, errors.New("passwordreset: link generator is required")
	}
	if config.Sender == nil {
		return nil, errors.New("passwordreset: sender is required")
	}
	sharedBrand := config.SharedBrand
	if sharedBrand == "" {
		sharedBrand = "Sneat.app"
	}
	if len(sharedBrand) > 100 || strings.ContainsAny(sharedBrand, "\r\n") {
		return nil, errors.New("passwordreset: invalid shared brand")
	}
	sharedURL := config.SharedActionURL
	if sharedURL == "" {
		sharedURL = defaultSharedActionURL
	}
	sharedAction, err := parseActionURL(sharedURL)
	if err != nil {
		return nil, fmt.Errorf("passwordreset: invalid shared action URL: %w", err)
	}
	fromEmail := config.FromEmail
	if fromEmail == "" {
		fromEmail = defaultFromEmail
	}
	if _, err = parseEmail(fromEmail); err != nil {
		return nil, fmt.Errorf("passwordreset: invalid From email: %w", err)
	}
	products := make(map[string]Product, len(config.Products))
	for _, product := range config.Products {
		origin, err := parseOrigin(product.Origin)
		if err != nil {
			return nil, fmt.Errorf("passwordreset: invalid product origin %q: %w", product.Origin, err)
		}
		product.Origin = origin
		if len(product.Brand) > 100 || strings.ContainsAny(product.Brand, "\r\n") {
			return nil, fmt.Errorf("passwordreset: invalid brand for origin %q", origin)
		}
		if product.ActionURL != "" {
			if _, err = parseActionURL(product.ActionURL); err != nil {
				return nil, fmt.Errorf("passwordreset: invalid action URL for origin %q: %w", origin, err)
			}
		}
		if product.ContinueURL != "" {
			if _, err = validateContinueURL(product.ContinueURL, origin); err != nil {
				return nil, fmt.Errorf("passwordreset: invalid continue URL for origin %q: %w", origin, err)
			}
		}
		if product.Links != nil && (product.Links.DB == nil || product.Links.ClientIP == nil) {
			return nil, fmt.Errorf("passwordreset: sign-in links of origin %q need a database and a client address", origin)
		}
		if _, exists := products[origin]; exists {
			return nil, fmt.Errorf("passwordreset: duplicate product origin %q", origin)
		}
		products[origin] = product
	}
	limiter := config.Limiter
	if limiter == nil {
		limiter = NewMemoryLimiter(5, time.Hour, 10000)
	}
	observer := config.Observer
	if observer == nil {
		observer = ObserverFunc(func(context.Context, Outcome) {})
	}
	emailSignInLinkGenerator := config.EmailSignInLinkGenerator
	if emailSignInLinkGenerator == nil {
		if gen, ok := config.LinkGenerator.(EmailSignInLinkGenerator); ok {
			emailSignInLinkGenerator = gen
		}
	}
	return &Service{
		products: products, sharedAction: sharedAction, fromEmail: fromEmail, sharedBrand: sharedBrand,
		trustedClientIP:          config.TrustedClientIP,
		linkGenerator:            config.LinkGenerator,
		emailSignInLinkGenerator: emailSignInLinkGenerator,
		sender:                   config.Sender, limiter: limiter, observer: observer,
	}, nil
}

// RegisterHTTPRoutes mounts the app-specific endpoints into a sneat-go
// extension.
func RegisterHTTPRoutes(handle extension.HTTPHandleFunc, service *Service) error {
	if handle == nil {
		return errors.New("passwordreset: route registrar is required")
	}
	if service == nil {
		return errors.New("passwordreset: service is required")
	}
	handle(http.MethodPost, RequestPasswordResetPath, service.handleRequest)
	if service.emailSignInLinkGenerator != nil {
		handle(http.MethodPost, RequestEmailSignInLinkPath, service.handleEmailSignInLinkRequest)
	}
	return nil
}

type request struct {
	Email     string `json:"email"`
	ReturnURL string `json:"returnUrl"`
}

type actionFlow struct {
	defaultContinueURL func(product Product, origin string) string
	ipKeyPrefix        string
	emailKeyPrefix     string
	expectedMode       string
	handleCodeInApp    bool
	generateLink       func(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error)
	buildEmail         func(from, to, brand, link string) emails.Email
}

func (s *Service) handleRequest(w http.ResponseWriter, r *http.Request) {
	s.handleActionRequest(w, r, actionFlow{
		defaultContinueURL: func(product Product, origin string) string {
			if product.ContinueURL != "" {
				return product.ContinueURL
			}
			return origin + "/login"
		},
		ipKeyPrefix:     "ip:",
		emailKeyPrefix:  "email:",
		expectedMode:    "resetPassword",
		handleCodeInApp: false,
		generateLink:    s.linkGenerator.GeneratePasswordResetLink,
		buildEmail:      buildEmail,
	})
}

func (s *Service) handleEmailSignInLinkRequest(w http.ResponseWriter, r *http.Request) {
	s.handleActionRequest(w, r, actionFlow{
		defaultContinueURL: func(_ Product, origin string) string {
			return origin + "/sign-in-from-email-link"
		},
		ipKeyPrefix:     "signin-ip:",
		emailKeyPrefix:  "signin-email:",
		expectedMode:    "signIn",
		handleCodeInApp: true,
		generateLink:    s.emailSignInLinkGenerator.GenerateEmailSignInLink,
		buildEmail:      buildSignInLinkEmail,
	})
}

func (s *Service) handleActionRequest(w http.ResponseWriter, r *http.Request, flow actionFlow) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body request
	reader := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	if err := json.UnmarshalRead(reader, &body, jsonv1.DefaultOptionsV1()); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	email, err := parseEmail(body.Email)
	if err != nil || len(body.ReturnURL) > maxReturnURLBytes {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	origin, err := parseOrigin(r.Header.Get("Origin"))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	product, ok := s.products[origin]
	if !ok {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	continueURL := flow.defaultContinueURL(product, origin)
	if body.ReturnURL != "" {
		continueURL, err = validateContinueURL(body.ReturnURL, origin)
		if err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
	}
	if flow.handleCodeInApp && product.Links != nil {
		s.sendLink(w, r, product, flow, email, continueURL)
		return
	}
	// Refuse an already limited IP before spending the shared email budget.
	// The host's trusted resolver supplies this key; the service never reads
	// forwarding headers itself.
	if s.trustedClientIP != nil {
		if clientIP := s.trustedClientIP(r); clientIP != "" {
			if allowed, limiterErr := s.limiter.Allow(r.Context(), prefixedIPKey(flow.ipKeyPrefix, clientIP)); limiterErr != nil || !allowed {
				s.observe(r.Context(), refusalOutcome(limiterErr))
				writeAccepted(w)
				return
			}
		}
	}
	if allowed, limiterErr := s.limiter.Allow(r.Context(), prefixedEmailKey(flow.emailKeyPrefix, email)); limiterErr != nil || !allowed {
		s.observe(r.Context(), refusalOutcome(limiterErr))
		writeAccepted(w)
		return
	}
	// Deliberately keep unknown users, provider failures, and delivery failures
	// indistinguishable. Do not log the email, generated link, or message body.
	_ = s.deliver(r, product, flow, email, continueURL)
	writeAccepted(w)
}

// deliver makes the link and sends it.
func (s *Service) deliver(r *http.Request, product Product, flow actionFlow, email, continueURL string) error {
	settings := &auth.ActionCodeSettings{URL: continueURL, HandleCodeInApp: flow.handleCodeInApp}
	generatedURL, err := flow.generateLink(r.Context(), email, settings)
	if err != nil {
		s.observe(r.Context(), OutcomeLinkGenerationError)
	} else {
		actionURL := s.sharedAction
		if product.ActionURL != "" {
			if parsed, parseErr := parseActionURL(product.ActionURL); parseErr == nil {
				actionURL = parsed
			}
		}
		var actionLink string
		actionLink, err = rewriteActionLink(generatedURL, actionURL, flow.expectedMode, continueURL)
		if err != nil {
			s.observe(r.Context(), OutcomeLinkValidationError)
		} else {
			brand := product.Brand
			if brand == "" {
				brand = s.sharedBrand
			}
			err = s.sender.Send(r.Context(), flow.buildEmail(s.fromEmail, email, brand, actionLink))
			if err != nil {
				s.observe(r.Context(), OutcomeEmailSendError)
			} else {
				s.observe(r.Context(), OutcomeAccepted)
			}
		}
	}
	return err
}

func (s *Service) observe(ctx context.Context, outcome Outcome) {
	if s.observer != nil {
		s.observer.Observe(ctx, outcome)
	}
}

// refusalOutcome classifies a request the limiter refused: either the limiter
// failed (err != nil) or it denied the key. Callers reach it only in those
// cases, so there is no accepted outcome to return.
func refusalOutcome(err error) Outcome {
	if err != nil {
		return OutcomeRateLimitError
	}
	return OutcomeRateLimited
}

func writeAccepted(w http.ResponseWriter) {
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func buildEmail(from, to, brand, link string) emails.Email {
	subject := "Reset your " + brand + " password"
	textBody := "We received a request to reset your " + brand + " password.\n\n" + link + "\n\nIf you did not request this, you can ignore this email."
	htmlBody := template.HTML("<p>We received a request to reset your " + template.HTMLEscapeString(brand) + " password.</p><p><a href=\"" + template.HTMLEscapeString(link) + "\">Reset your password</a></p><p>If you did not request this, you can ignore this email.</p>")
	fromAddress, _ := mail.ParseAddress(from)
	fromAddress.Name = brand
	return emails.Email{From: fromAddress.String(), To: []string{to}, Subject: subject, Text: textBody, HTML: string(htmlBody)}
}

func buildSignInLinkEmail(from, to, brand, link string) emails.Email {
	subject := "Sign in to " + brand
	textBody := "We received a request to sign in to " + brand + " using this email address.\n\n" + link + "\n\nDo not forward this email. Anyone with this link could sign in.\n\nIf you did not request this, you can ignore this email."
	htmlBody := template.HTML("<p>We received a request to sign in to " + template.HTMLEscapeString(brand) + " using this email address.</p><p><a href=\"" + template.HTMLEscapeString(link) + "\">Sign in to " + template.HTMLEscapeString(brand) + "</a></p><p>Do not forward this email. Anyone with this link could sign in.</p><p>If you did not request this, you can ignore this email.</p>")
	fromAddress, _ := mail.ParseAddress(from)
	fromAddress.Name = brand
	return emails.Email{From: fromAddress.String(), To: []string{to}, Subject: subject, Text: textBody, HTML: string(htmlBody)}
}

func parseEmail(value string) (string, error) {
	if value == "" || len(value) > maxEmailBytes || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("invalid email")
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || strings.ContainsAny(parsed.Address, " \t") {
		return "", errors.New("invalid email")
	}
	return parsed.Address, nil
}

func parseOrigin(raw string) (string, error) {
	if raw == "" || len(raw) > 512 || strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("invalid origin")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid origin")
	}
	validScheme := u.Scheme == "https" || (u.Scheme == "http" && isLocalHost(u.Hostname()))
	if !validScheme {
		return "", errors.New("origin must use HTTPS")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func isLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func validateContinueURL(raw, origin string) (string, error) {
	if raw == "" || len(raw) > maxReturnURLBytes || strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("invalid continue URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("invalid continue URL")
	}
	if u.IsAbs() {
		parsedOrigin, originErr := parseOrigin(u.Scheme + "://" + u.Host)
		if originErr != nil || parsedOrigin != origin {
			return "", errors.New("continue URL origin mismatch")
		}
	} else if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "", errors.New("continue URL must be same-origin")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if u.IsAbs() {
		return u.String(), nil
	}
	base, _ := url.Parse(origin)
	base.Path = u.Path
	base.RawPath = u.RawPath
	base.RawQuery = u.RawQuery
	return base.String(), nil
}

func parseActionURL(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return nil, errors.New("invalid action URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/__/auth/action" {
		return nil, errors.New("action URL must be an HTTPS /__/auth/action URL")
	}
	return u, nil
}

func rewriteActionLink(raw string, actionURL *url.URL, expectedMode, expectedContinueURL string) (string, error) {
	generated, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid generated action link")
	}
	validScheme := generated.Scheme == "https" || (generated.Scheme == "http" && isLocalHost(generated.Hostname()))
	if !validScheme || generated.Host == "" || generated.User != nil || generated.Fragment != "" {
		return "", errors.New("invalid generated action link")
	}
	query, err := url.ParseQuery(generated.RawQuery)
	if err != nil || query.Get("mode") != expectedMode || query.Get("oobCode") == "" || query.Get("continueUrl") != expectedContinueURL {
		return "", errors.New("generated action link is incomplete")
	}
	// Copy only trusted destination fields; keep the original escaped query
	// byte-for-byte so Firebase codes and parameters survive the host change.
	result := *actionURL
	result.RawQuery = generated.RawQuery
	return result.String(), nil
}

func emailKey(email string) string {
	return prefixedEmailKey("email:", email)
}

func prefixedEmailKey(prefix, email string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(email)))
	return prefix + hex.EncodeToString(digest[:])
}

func ipKey(remoteAddr string) string {
	return prefixedIPKey("ip:", remoteAddr)
}

func prefixedIPKey(prefix, remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if len(host) > 128 || strings.ContainsAny(host, "\r\n") {
		host = "invalid"
	}
	return prefix + host
}

// MemoryLimiter is a bounded fixed-window limiter suitable for one process.
// Multi-instance deployments should inject a shared limiter implementation.
type MemoryLimiter struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	capacity int
	entries  map[string]limitEntry
}

type limitEntry struct {
	count int
	start time.Time
}

func NewMemoryLimiter(max int, window time.Duration, capacity int) *MemoryLimiter {
	if max < 1 {
		max = 5
	}
	if window <= 0 {
		window = time.Hour
	}
	if capacity < 1 {
		capacity = 10000
	}
	return &MemoryLimiter{max: max, window: window, capacity: capacity, entries: make(map[string]limitEntry)}
}

func (l *MemoryLimiter) Allow(_ context.Context, key string) (bool, error) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, exists := l.entries[key]
	if exists && now.Sub(entry.start) < l.window {
		if entry.count >= l.max {
			return false, nil
		}
		entry.count++
		l.entries[key] = entry
		return true, nil
	}
	if !exists && len(l.entries) >= l.capacity {
		for candidate, old := range l.entries {
			if now.Sub(old.start) >= l.window {
				delete(l.entries, candidate)
			}
		}
		if len(l.entries) >= l.capacity {
			return false, nil
		}
	}
	l.entries[key] = limitEntry{count: 1, start: now}
	return true, nil
}

type firebasePasswordResetClient interface {
	PasswordResetLinkWithSettings(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error)
	EmailSignInLink(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error)
}

// FirebaseLinkGenerator adapts the Firebase Admin SDK to LinkGenerator and
// EmailSignInLinkGenerator.
type FirebaseLinkGenerator struct {
	client firebasePasswordResetClient
}

var (
	_ LinkGenerator            = (*FirebaseLinkGenerator)(nil)
	_ EmailSignInLinkGenerator = (*FirebaseLinkGenerator)(nil)
)

// NewFirebaseLinkGenerator initializes an Admin SDK app using the runtime's
// Application Default Credentials and project configuration.
func NewFirebaseLinkGenerator(ctx context.Context) (*FirebaseLinkGenerator, error) {
	return NewFirebaseLinkGeneratorWithProject(ctx, "")
}

// NewFirebaseLinkGeneratorWithProject initializes an Admin SDK app for the
// supplied Firebase project. An empty project ID uses runtime configuration.
func NewFirebaseLinkGeneratorWithProject(ctx context.Context, projectID string) (*FirebaseLinkGenerator, error) {
	var config *firebase.Config
	if projectID != "" {
		config = &firebase.Config{ProjectID: projectID}
	}
	app, err := firebase.NewApp(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("passwordreset: initialize Firebase Admin: %w", err)
	}
	client, err := app.Auth(ctx)
	if err != nil {
		return nil, fmt.Errorf("passwordreset: initialize Firebase Auth: %w", err)
	}
	return &FirebaseLinkGenerator{client: client}, nil
}

func (g *FirebaseLinkGenerator) GeneratePasswordResetLink(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error) {
	if g == nil || g.client == nil {
		return "", errors.New("passwordreset: Firebase Auth client is not configured")
	}
	return g.client.PasswordResetLinkWithSettings(ctx, email, settings)
}

func (g *FirebaseLinkGenerator) GenerateEmailSignInLink(ctx context.Context, email string, settings *auth.ActionCodeSettings) (string, error) {
	if g == nil || g.client == nil {
		return "", errors.New("passwordreset: Firebase Auth client is not configured")
	}
	return g.client.EmailSignInLink(ctx, email, settings)
}
