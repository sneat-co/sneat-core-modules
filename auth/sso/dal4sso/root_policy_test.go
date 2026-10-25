package dal4sso

import (
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// Exercise actual deployment placement rules, never a test-specific allowlist.
func protectedStoreDB(t *testing.T) dal.DB {
	t.Helper()
	db, e := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if e != nil {
		t.Fatal(e)
	}
	return db
}

func TestGlobalSSOKeyOwnershipAndTenantConfigBoundary(t *testing.T) {
	expected := record.NewKeyWithID("ext", "sso")
	for _, key := range []*record.Key{domainKey("domain.test"), hostKey("login.test"), flowKey("state"), identityKey("identity"), exchangeKey("exchange"), auditKey("audit")} {
		if !reflect.DeepEqual(key.Parent(), expected) {
			t.Fatalf("global SSO key escaped owner: %s", key)
		}
	}
	config := configKey("tenant")
	if config.String() != "spaces/tenant/ext/sso" {
		t.Fatalf("tenant config moved: %s", config)
	}
}
