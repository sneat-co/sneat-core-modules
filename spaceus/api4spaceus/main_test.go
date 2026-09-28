package api4spaceus

import (
	"net/http"
	"os"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestMain(m *testing.M) {
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	os.Exit(m.Run())
}
