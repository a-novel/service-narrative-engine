package handlers

import (
	"context"
	"net/http"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/logging"
	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
)

// RestPluginMessagesUpdateService is the core operation [RestPluginMessagesUpdate] delegates to.
type RestPluginMessagesUpdateService interface {
	Exec(ctx context.Context, request *core.PluginMessagesUpdateRequest) error
}

// RestPluginMessagesUpdateRequest is the JSON body the update-messages endpoint accepts: translations of one
// version of a plugin.
//
// The body is closed, as [RestPluginVersionPublishRequest] is: the write replaces each language it names
// whole, so a member dropped in silence would be lost.
type RestPluginMessagesUpdateRequest struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`

	// Languages holds the translations to store by language, a BCP 47 tag in its canonical spelling.
	Languages map[string]PluginTranslation `json:"languages"`
}

// RestPluginMessagesUpdate is the HTTP handler for the update-messages endpoint. It responds 204 once the
// version holds each language of the body in place of the one it held, and 409 when a token no newer than
// the one of the last write of them signed the request.
//
// The route verifies its caller, an API key, before this handler runs. The handler reads the "iat" of the
// request token from the request's context, and no user.
type RestPluginMessagesUpdate struct {
	service RestPluginMessagesUpdateService
	logger  logging.Log
}

func NewRestPluginMessagesUpdate(
	service RestPluginMessagesUpdateService, logger logging.Log,
) *RestPluginMessagesUpdate {
	return &RestPluginMessagesUpdate{service: service, logger: logger}
}

func (handler *RestPluginMessagesUpdate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer().Start(r.Context(), "rest.PluginMessagesUpdate")
	defer span.End()

	var request RestPluginMessagesUpdateRequest

	err := httpf.DecodeClosedJSON(r.Body, &request)
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, decodeErrors, err)

		return
	}

	// The iat is absent for a request the route took without a token, as a local stack does.
	issuedAt, _ := servicejsonkeys.RequestTokenIssuedAt(ctx)

	err = handler.service.Exec(ctx, &core.PluginMessagesUpdateRequest{
		Plugin:    request.Plugin,
		Version:   request.Version,
		Languages: loadPluginTranslations(request.Languages),
		IssuedAt:  issuedAt,
	})
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, pluginErrors, tagField(err))

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
