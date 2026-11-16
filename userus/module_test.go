package userus

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-go-core/extension"
)

func TestModule(t *testing.T) {
	m := Extension()
	extension.AssertExtension(t, m, extension.Expected{
		ExtID:         const4userus.ExtensionID,
		HandlersCount: 5,
		DelayersCount: 1,
	})
}

func TestExtensionWithOptionsRefusesUnknownRegistrationApp(t *testing.T) {
	config, err := ExtensionWithOptions("not-a-catalog-app", "operator-1")
	if err == nil || config != nil || !strings.Contains(err.Error(), `unknown trusted registration app "not-a-catalog-app"`) {
		t.Fatalf("config=%v err=%v, want the unknown-app refusal", config, err)
	}
	config, err = ExtensionWithOptions("datatug", "operator-1")
	if err != nil || config == nil {
		t.Fatalf("catalog app refused: config=%v err=%v", config, err)
	}
}

func TestExtensionWithOperatorUIDsRegistersUnboundModule(t *testing.T) {
	extension.AssertExtension(t, ExtensionWithOperatorUIDs("operator-1"), extension.Expected{
		ExtID:         const4userus.ExtensionID,
		HandlersCount: 5,
		DelayersCount: 1,
	})
}
