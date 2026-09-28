package auth

import (
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-go-core/extension"
)

func TestModule(t *testing.T) {
	m := Extension()
	if m == nil {
		t.Fatal("ExtID() returned nil")
	}
	handle := func(method, path string, handler http.HandlerFunc) {}
	m.Register(extension.NewModuleRegistrationArgs(handle, nil))
}
