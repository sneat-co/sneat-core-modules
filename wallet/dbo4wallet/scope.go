package dbo4wallet

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

var (
	scopedCurrencyRegex = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Z]{3}$`)
	productSlugRegex    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// IsScopedCurrency reports whether key is a syntactically valid product-scoped currency
// key: ^[a-z][a-z0-9-]*:[A-Z]{3}$ (e.g. committedme:EUR, my-app:USD).
// This check is purely syntactic: no registry lookup is performed.
func IsScopedCurrency(currency string) bool {
	return scopedCurrencyRegex.MatchString(currency)
}

// ParseScopedCurrency splits a scoped currency key into product slug and currency code.
func ParseScopedCurrency(key string) (product, currency string, ok bool) {
	if !IsScopedCurrency(key) {
		return "", "", false
	}
	idx := strings.IndexByte(key, ':')
	return key[:idx], key[idx+1:], true
}

// ScopeProduct returns the product slug portion of a scoped currency key, or empty string.
func ScopeProduct(key string) string {
	prod, _, _ := ParseScopedCurrency(key)
	return prod
}

// ValidateProductSlug checks whether product matches ^[a-z][a-z0-9-]*$.
func ValidateProductSlug(product string) error {
	if !productSlugRegex.MatchString(product) {
		return fmt.Errorf("invalid product slug %q: must match ^[a-z][a-z0-9-]*$", product)
	}
	return nil
}

// ErrScopedCurrencyNotAllowed is returned when an unregistered scope, an unregistered
// operation, a direct payment, or an unauthorized conversion is attempted.
var ErrScopedCurrencyNotAllowed = errors.New("operation not allowed for a scoped currency")

// Business refusal error codes (§4.10):
const (
	RefusalStale                 = "stale"
	RefusalInsufficientAvailable = "insufficient_available"
	RefusalFloor                 = "floor"
	RefusalHoldNotFound          = "hold_not_found"
	RefusalScopeRefused          = "scope_refused"
)

var (
	ErrWalletStale           = errors.New(RefusalStale)
	ErrInsufficientAvailable = errors.New(RefusalInsufficientAvailable)
	ErrFloor                 = errors.New(RefusalFloor)
	ErrHoldNotFound          = errors.New(RefusalHoldNotFound)
	ErrScopeRefused          = errors.New(RefusalScopeRefused)
)

// Closed CommittedMe operation vocabulary constants:
const (
	CommittedMeProduct = "committedme"
	OpCmHold           = "cm-hold"
	OpCmHoldRelease    = "cm-hold-release"
	OpCmCharge         = "cm-charge"
	OpCmCredit         = "cm-credit"
	OpCmReversal       = "cm-reversal"
)

// ScopeSpec defines a registered product scope's policy.
type ScopeSpec struct {
	Product                    string   `json:"product"`
	Currencies                 []string `json:"currencies"`
	TopUpAllowed               bool     `json:"topUpAllowed"`
	RefundableToOriginalMethod bool     `json:"refundableToOriginalMethod"`
	MaxOverdraft               int      `json:"maxOverdraft"`
	Operations                 []string `json:"operations"`
}

var (
	scopeRegistryMu sync.RWMutex
	scopeRegistry   = make(map[string]ScopeSpec)
)

// RegisterScope registers a product scope policy with the shared wallet registry.
// Gates moves only: reading or saving an existing scoped item validates without registration.
func RegisterScope(spec ScopeSpec) error {
	if err := ValidateProductSlug(spec.Product); err != nil {
		return err
	}
	if len(spec.Currencies) == 0 {
		return errors.New("scope must specify at least one currency")
	}
	for _, c := range spec.Currencies {
		if len(c) != 3 || strings.ToUpper(c) != c {
			return fmt.Errorf("invalid currency %q in scope %s: must be 3 uppercase letters", c, spec.Product)
		}
	}
	if spec.MaxOverdraft < 0 {
		return errors.New("maxOverdraft cannot be negative")
	}
	// Defensively copy slices to prevent external mutation (M6)
	stored := spec
	stored.Currencies = append([]string(nil), spec.Currencies...)
	stored.Operations = append([]string(nil), spec.Operations...)

	scopeRegistryMu.Lock()
	defer scopeRegistryMu.Unlock()
	scopeRegistry[spec.Product] = stored
	return nil
}

// GetScopeSpec returns the registered scope spec for product, if present.
// Slices are copied to prevent caller mutation of the registry (M6).
func GetScopeSpec(product string) (ScopeSpec, bool) {
	scopeRegistryMu.RLock()
	defer scopeRegistryMu.RUnlock()
	spec, ok := scopeRegistry[product]
	if !ok {
		return ScopeSpec{}, false
	}
	copySpec := spec
	copySpec.Currencies = append([]string(nil), spec.Currencies...)
	copySpec.Operations = append([]string(nil), spec.Operations...)
	return copySpec, true
}

// ResetScopeRegistry clears all registrations (primarily for testing isolation).
func ResetScopeRegistry() {
	scopeRegistryMu.Lock()
	defer scopeRegistryMu.Unlock()
	scopeRegistry = make(map[string]ScopeSpec)
}

// ValidateScopeMove validates that a scoped currency and requested operation are registered.
// Rejects empty operation (M1). Defensively copies slices before returning.
func ValidateScopeMove(currency, operation string) (ScopeSpec, error) {
	if operation == "" {
		return ScopeSpec{}, ErrScopedCurrencyNotAllowed
	}
	product, cur, ok := ParseScopedCurrency(currency)
	if !ok {
		return ScopeSpec{}, ErrScopedCurrencyNotAllowed
	}
	scopeRegistryMu.RLock()
	defer scopeRegistryMu.RUnlock()
	spec, registered := scopeRegistry[product]
	if !registered {
		return ScopeSpec{}, ErrScopedCurrencyNotAllowed
	}
	var curSupported bool
	for _, c := range spec.Currencies {
		if c == cur {
			curSupported = true
			break
		}
	}
	if !curSupported {
		return ScopeSpec{}, ErrScopedCurrencyNotAllowed
	}
	var opAllowed bool
	for _, op := range spec.Operations {
		if op == operation {
			opAllowed = true
			break
		}
	}
	if !opAllowed {
		return ScopeSpec{}, ErrScopedCurrencyNotAllowed
	}

	copySpec := spec
	copySpec.Currencies = append([]string(nil), spec.Currencies...)
	copySpec.Operations = append([]string(nil), spec.Operations...)
	return copySpec, nil
}
