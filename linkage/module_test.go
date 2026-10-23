package linkage

import (
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-go-core/extension"
)

func TestExtension(t *testing.T) {
	m := Extension()
	if m == nil {
		t.Fatal("Extension() returned nil")
	}
	handle := func(method, path string, handler http.HandlerFunc) {}
	m.Register(extension.NewModuleRegistrationArgs(handle, nil))
}
