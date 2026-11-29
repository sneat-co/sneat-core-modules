package dbo4wallet

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/strongo/validation"
)

// Per-product wallets (founder, 2026-11-29: "Each product separate wallet for
// now"). A product's wallet lives in the same users/{uid}.wallet map under the
// key "{product}:{CUR}", e.g. "committedme:EUR". A plain "{CUR}" key stays valid
// and is the future general Sneat wallet; game coins stay on the plain COIN key.
// Callers never build keys: they pass a Product and core calls WalletKey.

var (
	scopedCurrencyRegex = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Z]{3}$`)
	productSlugRegex    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// IsScopedCurrency reports whether key is a syntactically valid product wallet
// key: ^[a-z][a-z0-9-]*:[A-Z]{3}$ (e.g. committedme:EUR). It performs no
// registry lookup.
func IsScopedCurrency(key string) bool {
	return scopedCurrencyRegex.MatchString(key)
}

// ParseScopedCurrency splits a product wallet key into product slug and ISO currency.
func ParseScopedCurrency(key string) (product, currency string, ok bool) {
	if !IsScopedCurrency(key) {
		return "", "", false
	}
	idx := strings.IndexByte(key, ':')
	return key[:idx], key[idx+1:], true
}

// ValidateProductSlug checks that product matches ^[a-z][a-z0-9-]*$.
func ValidateProductSlug(product string) error {
	if !productSlugRegex.MatchString(product) {
		return fmt.Errorf("invalid product slug %q: must match ^[a-z][a-z0-9-]*$", product)
	}
	return nil
}

// ErrScopedCurrencyNotAllowed is returned when a product, currency or operation
// is not registered for a product wallet.
var ErrScopedCurrencyNotAllowed = errors.New("operation not allowed for a product wallet")

// ScopeSpec is a registered product wallet's policy.
type ScopeSpec struct {
	Product      string   `json:"product"`
	Currencies   []string `json:"currencies"`
	TopUpAllowed bool     `json:"topUpAllowed"`
}

var (
	scopeRegistryMu sync.RWMutex
	scopeRegistry   = make(map[string]ScopeSpec)
)

// RegisterScope registers a product's wallet policy. Registering the same spec
// again is a no-op; registering a different spec for a registered product is an
// error (use ResetScopeRegistry in tests). Every
// process that writes user records must register the products it handles before
// the first product key is read or written: the wallet validator refuses keys
// of unregistered products.
func RegisterScope(spec ScopeSpec) error {
	if err := ValidateProductSlug(spec.Product); err != nil {
		return err
	}
	if len(spec.Currencies) == 0 {
		return errors.New("scope must specify at least one currency")
	}
	for _, c := range spec.Currencies {
		if IsGameCurrency(c) {
			return fmt.Errorf("%w: %s in scope %s", ErrGameCurrencyNotAllowed, c, spec.Product)
		}
		if err := validateCurrencyCode(c); err != nil {
			return fmt.Errorf("invalid currency in scope %s: %w", spec.Product, err)
		}
	}
	stored := spec
	stored.Currencies = append([]string(nil), spec.Currencies...)
	scopeRegistryMu.Lock()
	defer scopeRegistryMu.Unlock()
	if prev, ok := scopeRegistry[spec.Product]; ok {
		if !sameScope(prev, stored) {
			return fmt.Errorf("product %q is already registered with a different scope", spec.Product)
		}
		return nil
	}
	scopeRegistry[spec.Product] = stored
	return nil
}

func sameScope(a, b ScopeSpec) bool {
	if a.Product != b.Product || a.TopUpAllowed != b.TopUpAllowed {
		return false
	}
	ac, bc := slices.Clone(a.Currencies), slices.Clone(b.Currencies)
	slices.Sort(ac)
	slices.Sort(bc)
	return slices.Equal(ac, bc)
}

// GetScopeSpec returns the registered spec of product, with a copied slice.
func GetScopeSpec(product string) (ScopeSpec, bool) {
	scopeRegistryMu.RLock()
	defer scopeRegistryMu.RUnlock()
	spec, ok := scopeRegistry[product]
	if !ok {
		return ScopeSpec{}, false
	}
	spec.Currencies = append([]string(nil), spec.Currencies...)
	return spec, true
}

// ResetScopeRegistry clears all registrations (test isolation).
func ResetScopeRegistry() {
	scopeRegistryMu.Lock()
	defer scopeRegistryMu.Unlock()
	scopeRegistry = make(map[string]ScopeSpec)
}

func registeredScope(product, currency string) (ScopeSpec, error) {
	spec, ok := GetScopeSpec(product)
	if !ok {
		return ScopeSpec{}, fmt.Errorf("%w: product %q is not registered", ErrScopedCurrencyNotAllowed, product)
	}
	for _, c := range spec.Currencies {
		if c == currency {
			return spec, nil
		}
	}
	return ScopeSpec{}, fmt.Errorf("%w: product %q has no %s wallet", ErrScopedCurrencyNotAllowed, product, currency)
}

// WalletKey is the one place that builds the key of users/{uid}.wallet for a
// product and an ISO currency. An empty product returns the plain currency key
// (general wallet and game coins). A product requires a registered product and
// currency and refuses game currencies.
func WalletKey(product, currency string) (string, error) {
	if product == "" {
		if strings.Contains(currency, ":") {
			return "", fmt.Errorf("%w: currency %q looks like a product wallet key", ErrScopedCurrencyNotAllowed, currency)
		}
		return currency, nil
	}
	if IsGameCurrency(currency) {
		return "", fmt.Errorf("%w: %s has no product wallet", ErrGameCurrencyNotAllowed, currency)
	}
	if err := ValidateProductSlug(product); err != nil {
		return "", err
	}
	if _, err := registeredScope(product, currency); err != nil {
		return "", err
	}
	return product + ":" + currency, nil
}

// TopUpWalletKey is WalletKey for a card or bot top-up: a product wallet must
// also allow top-ups.
func TopUpWalletKey(product, currency string) (string, error) {
	key, err := WalletKey(product, currency)
	if err != nil || product == "" {
		return key, err
	}
	if spec, _ := GetScopeSpec(product); !spec.TopUpAllowed {
		return "", fmt.Errorf("%w: product %q does not allow top-ups", ErrScopedCurrencyNotAllowed, product)
	}
	return key, nil
}

// WalletItemOf returns the wallet item of a product and currency (zero value
// when absent), or the key error.
func (w WithWallet) WalletItemOf(product, currency string) (WalletItem, error) {
	key, err := WalletKey(product, currency)
	if err != nil {
		return WalletItem{}, err
	}
	return w.Wallet[key], nil
}

// GetProductBalance is GetBalance for a product wallet. An invalid or
// unregistered product has no balance.
func (w WithWallet) GetProductBalance(product, currency string) int {
	item, err := w.WalletItemOf(product, currency)
	if err != nil {
		return 0
	}
	return item.Balance
}

// validateOptionalProduct checks the optional product field of a stored side
// record: empty (general wallet) or a valid slug.
func validateOptionalProduct(product string) error {
	if product == "" {
		return nil
	}
	if err := ValidateProductSlug(product); err != nil {
		return validation.NewErrBadRecordFieldValue("product", err.Error())
	}
	return nil
}
