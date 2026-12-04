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
// now"; product mandatory on every key, backstage#854). A product's wallet lives
// in the users/{uid}.wallet map under the key "{product}:{CUR}", e.g.
// "committedme:EUR". There are NO plain "{CUR}" keys: the general Sneat wallet is
// "sneat:EUR" and game coins are "games:COIN". Callers never build keys: they
// pass a Product and core calls WalletKey.

const (
	// ProductSneat is the general Sneat wallet (sneat:EUR, sneat:XTR for SneatBot Stars).
	ProductSneat = "sneat"
	// ProductGames holds game coins, one pile shared by all games (games:COIN).
	ProductGames = "games"
)

// RegisterCoreScopes registers the two core-known products. Every host (any
// process that reads or writes user records) calls this ONE function, then
// registers its own products with RegisterScope. It is idempotent.
func RegisterCoreScopes() error {
	for _, spec := range []ScopeSpec{
		{Product: ProductSneat, Currencies: []string{EUR, USD, TelegramStarsCurrency}, TopUpAllowed: true},
		{Product: ProductGames, Currencies: []string{GameCoinCurrency}},
	} {
		if err := RegisterScope(spec); err != nil {
			return err
		}
	}
	return nil
}

var (
	scopedCurrencyRegex = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Z][A-Z_]{2,7}$`)
	productSlugRegex    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// IsScopedCurrency reports whether key is a syntactically valid product wallet
// key: ^[a-z][a-z0-9-]*:[A-Z][A-Z_]{2,7}$ (e.g. committedme:EUR, games:COIN). It performs no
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

// ErrProductRequired is returned when a wallet operation names no product.
var ErrProductRequired = errors.New("a product is required for every wallet key")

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
		// Game coins live only in the games product; TEST_XTR (an isolated free
		// test currency) and BONUS (a product bonus credit) may be offered by any
		// product. All stay guarded against
		// every real-money operation by IsGameCurrency.
		if c == GameCoinCurrency && spec.Product != ProductGames {
			return fmt.Errorf("%w: %s only belongs to product %s", ErrGameCurrencyNotAllowed, c, ProductGames)
		}
		if err := validateCurrencyCode(c); err != nil {
			return fmt.Errorf("invalid currency in scope %s: %w", spec.Product, err)
		}
	}
	if spec.Product == ProductGames && (len(spec.Currencies) != 1 || spec.Currencies[0] != GameCoinCurrency || spec.TopUpAllowed) {
		return fmt.Errorf("product %s offers only %s and is never top-up-able", ProductGames, GameCoinCurrency)
	}
	if spec.TopUpAllowed {
		for _, c := range spec.Currencies {
			if IsGameCurrency(c) {
				return fmt.Errorf("%w: %s is never top-up-able", ErrGameCurrencyNotAllowed, c)
			}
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
// product and a currency. The product is mandatory (ErrProductRequired) and must
// be registered with that currency.
func WalletKey(product, currency string) (string, error) {
	if product == "" {
		return "", ErrProductRequired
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
	if err != nil {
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

// GetProductBalance returns the balance of a product wallet. An empty,
// invalid or unregistered product has no balance.
func (w WithWallet) GetProductBalance(product, currency string) int {
	item, err := w.WalletItemOf(product, currency)
	if err != nil {
		return 0
	}
	return item.Balance
}

// validateOptionalProduct checks the optional product field of a stored side
// record: empty (old rows and direct payments, which touch no wallet) or a valid slug.
func validateOptionalProduct(product string) error {
	if product == "" {
		return nil
	}
	if err := ValidateProductSlug(product); err != nil {
		return validation.NewErrBadRecordFieldValue("product", err.Error())
	}
	return nil
}
