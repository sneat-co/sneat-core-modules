package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
)

// RegisterHttpRoutes registers space routes
func RegisterHttpRoutes(handle extension.HTTPHandleFunc) {
	handle(http.MethodPost, "/v0/spaces/create_space", httpPostCreateSpace)
	// Unified space registration — see sneat-specs decision 0006. Every
	// product's registration form posts to register_space; list_manageable
	// answers "do I already have one of these?" before it does.
	handle(http.MethodPost, "/v0/spaces/register_space", httpPostRegisterSpace)
	handle(http.MethodPost, "/v0/spaces/list_manageable", httpPostListManageableSpaces)
	handle(http.MethodGet, "/v0/spaces/my_spaces", httpGetMySpaces)
	handle(http.MethodPost, "/v0/spaces/list_child_spaces", httpPostListChildSpaces)
	handle(http.MethodPost, "/v0/spaces/create_child_space", httpPostCreateChildSpace)
	handle(http.MethodPost, "/v0/spaces/delete_space", httpPostDeleteSpace)
	handle(http.MethodPost, "/v0/spaces/archive_space", httpPostArchiveSpace)
	handle(http.MethodPost, "/v0/spaces/restore_space", httpPostRestoreSpace)
	handle(http.MethodPost, "/v0/spaces/update_space_title", httpPostUpdateSpaceTitle)
	handle(http.MethodPost, "/v0/spaces/set_space_timezone", httpPostSetSpaceTimezone)
	//
	handle(http.MethodPost, "/v0/space/join_info", httpPostGetSpaceJoinInfo)
	handle(http.MethodPost, "/v0/space/refuse_to_join_space", httpPostRefuseToJoinSpace)
	handle(http.MethodPost, "/v0/space/add_metric", httpPostAddMetric)
	handle(http.MethodPost, "/v0/space/remove_metrics", httpPostRemoveMetrics)
	handle(http.MethodGet, "/v0/space", httpGetSpace)

	handle(http.MethodPost, "/v0/space/update_related", httpPostUpdateRelated)
}
