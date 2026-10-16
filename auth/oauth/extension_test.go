// Copyright 2026 Sneat.app

package oauth

import (
	"reflect"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/api4oauth"
)

func TestExtensionRegistersFirebaseAuthDomainAsKnownHost(t *testing.T) {
	config := Extension(nil, api4oauth.FirebaseWebConfig{AuthDomain: "auth.sneat.co"})
	if got, want := config.KnownHosts(), []string{"auth.sneat.co"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("known hosts=%v, want %v", got, want)
	}
}

func TestExtensionRegistersOAuthHostAndAuthDomainAsKnownHostsWhenSplit(t *testing.T) {
	config := Extension(nil, api4oauth.FirebaseWebConfig{AuthDomain: "auth.sneat.co", OAuthHost: "oauth.sneat.co"})
	if got, want := config.KnownHosts(), []string{"oauth.sneat.co", "auth.sneat.co"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("known hosts=%v, want %v", got, want)
	}
}
