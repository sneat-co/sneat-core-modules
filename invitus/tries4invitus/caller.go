package tries4invitus

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/netip"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

type callerKey struct{}

// caller is who tries codes: an account, or a network where nobody is signed in.
type caller struct {
	scope scope
	name  string
}

func (c caller) key() countKey { return countKey{c.scope, sha256.Sum256([]byte(c.name))} }

// WithVisitor names the caller of a route that works without signing in: the
// account when there is one, and otherwise the network, see SetClientAddress.
func WithVisitor(ctx context.Context, r *http.Request) context.Context {
	if token := sneatauth.AuthTokenFromContext(ctx); token != nil && token.UID != "" {
		return WithCaller(ctx, "user "+token.UID)
	}
	return context.WithValue(ctx, callerKey{}, caller{byNetwork, networkOf(r)})
}

// WithCaller names the one person who tries codes in ctx, for example in a bot
// where nobody is signed in to Sneat. For an account of Sneat the name is "user "
// and its ID.
func WithCaller(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller{byCaller, name})
}

// callerOf prefers the account. People behind one address, in an office or a
// mobile network, then do not share their tries.
func callerOf(ctx context.Context) caller {
	if c, ok := ctx.(facade.ContextWithUser); ok && c.User() != nil && c.User().GetUserID() != "" {
		return caller{byCaller, "user " + c.User().GetUserID()}
	}
	who, _ := ctx.Value(callerKey{}).(caller)
	return who
}

// clientAddress is set by the host, see SetClientAddress.
var clientAddress func(*http.Request) string

// SetClientAddress tells how to find the address of a visitor. Only the host
// knows which header its ingress sets. Until it is set, visitors who are not
// signed in have no limit of their own, because all of them would share it.
func SetClientAddress(address func(*http.Request) string) { clientAddress = address }

// networkOf names an IPv4 address, or an IPv6 /56, which one household may hold.
// It is "" when the address is not known.
func networkOf(r *http.Request) string {
	if clientAddress == nil {
		return ""
	}
	address, err := netip.ParseAddr(clientAddress(r))
	if err != nil {
		return ""
	}
	address = address.Unmap()
	if address.Is4() {
		return "network " + address.String()
	}
	prefix, _ := address.Prefix(56) // An IPv6 address has more than 56 bits.
	return "network " + prefix.String()
}
