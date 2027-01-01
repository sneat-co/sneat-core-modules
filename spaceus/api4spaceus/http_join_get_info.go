package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/httpserver"
)

// httpPostGetSpaceJoinInfo is an API endpoint that return space info for user willing to join
func httpPostGetSpaceJoinInfo(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequest(w, r, verify.DefaultJsonWithNoAuthRequired)
	if err != nil {
		httpserver.HandleError(ctx, err, "VerifyRequest", w, r)
		return
	}
	q := r.URL.Query()
	request := facade4invitus.JoinInfoRequest{
		InviteID: q.Get("id"),
	}
	if err = apicore.DecodeRequestBody(w, r, &request); err != nil {
		apicore.ReturnError(r.Context(), w, r, err)
		return
	}
	var response facade4invitus.JoinInfoResponse
	if response, err = getSpaceJoinInfo(tries4invitus.WithVisitor(ctx, r), request); err != nil {
		if tries4invitus.Refuse(w, err) {
			return
		}
		// Returning here WITHOUT writing a response gave the caller a bare
		// 200 with an empty body: an unknown or withdrawn invite looked like
		// success, and the join page spun on "Loading your invite…" forever.
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, response)
}

var getSpaceJoinInfo = facade4invitus.GetSpaceJoinInfo
