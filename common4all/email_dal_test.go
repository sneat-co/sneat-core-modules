package common4all

import (
	"strings"
	"testing"

	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
)

func TestGeneratedEmailIDRejectsUnexpectedAdapterType(t *testing.T) {
	_, err := generatedEmailID(dalrecord.NewKeyWithID(models4auth.EmailKind, int64(42)))
	if err == nil || !strings.Contains(err.Error(), "invalid string ID int64(42)") {
		t.Fatalf("generatedEmailID error = %v, want checked int64 type error", err)
	}
}
