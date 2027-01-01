package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// requestSpaceTimezone is a seam for handler tests.
var requestSpaceTimezone = facade4spaceus.RequestSpaceTimezone

// httpPostSetSpaceTimezone sets the time zone of a Space. Any member can, as
// in the Telegram bot.
func httpPostSetSpaceTimezone(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.SetSpaceTimezoneRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, requestSpaceTimezone(ctx, request)
		})
}
