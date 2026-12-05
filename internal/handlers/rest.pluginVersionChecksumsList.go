package handlers

import (
	"context"
	"net/http"

	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/logging"
	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
)

// RestPluginVersionChecksumsListService is the core operation [RestPluginVersionChecksumsList] delegates to.
type RestPluginVersionChecksumsListService interface {
	Exec(
		ctx context.Context, request *core.PluginVersionChecksumsListRequest,
	) (*core.PluginVersionChecksumsPage, error)
}

// RestPluginVersionChecksumsListRequest is the query parameters the list-checksums endpoint accepts.
type RestPluginVersionChecksumsListRequest struct {
	// Limit caps the page. Zero takes the default size.
	Limit int `schema:"limit"`
	// Offset is how many versions come before the page, oldest first.
	Offset int `schema:"offset"`
}

// RestPluginVersionChecksumsList is the HTTP handler for the list-checksums endpoint. It responds with a page
// of the versions of every plugin, oldest first, each with the checksums of its modules, and their total.
//
// The route verifies its caller, an API key, before this handler runs. The handler reads no user.
type RestPluginVersionChecksumsList struct {
	service RestPluginVersionChecksumsListService
	logger  logging.Log
}

func NewRestPluginVersionChecksumsList(
	service RestPluginVersionChecksumsListService, logger logging.Log,
) *RestPluginVersionChecksumsList {
	return &RestPluginVersionChecksumsList{service: service, logger: logger}
}

func (handler *RestPluginVersionChecksumsList) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer().Start(r.Context(), "rest.PluginVersionChecksumsList")
	defer span.End()

	var request RestPluginVersionChecksumsListRequest

	err := muxDecoder.Decode(&request, r.URL.Query())
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, decodeErrors, err)

		return
	}

	result, err := handler.service.Exec(ctx, &core.PluginVersionChecksumsListRequest{
		Limit:  request.Limit,
		Offset: request.Offset,
	})
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, pluginErrors, err)

		return
	}

	httpf.SendJSONStatus(w, span, http.StatusOK, loadPluginVersionChecksumsPage(result))
}
