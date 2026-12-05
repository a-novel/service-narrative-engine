package handlers

import (
	"context"
	"net/http"

	"github.com/samber/lo"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/logging"
	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
)

// RestPluginVersionProofsUpdateService is the core operation [RestPluginVersionProofsUpdate] delegates to.
type RestPluginVersionProofsUpdateService interface {
	Exec(ctx context.Context, request *core.PluginVersionProofsUpdateRequest) error
}

// RestPluginVersionProofsUpdateItem is one version of a [RestPluginVersionProofsUpdateRequest], with the proof
// it takes.
type RestPluginVersionProofsUpdateItem struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`

	// Proof is the token the API key of the request signed for the version, a compact JWT of type
	// "proof+jwt".
	Proof string `json:"proof"`
}

// RestPluginVersionProofsUpdateRequest is the JSON body the update-proofs endpoint accepts: new proofs of
// published versions.
//
// The body is closed, as [RestPluginVersionPublishRequest] is: the write replaces the proof of each version
// it names, so a member dropped in silence would be lost.
type RestPluginVersionProofsUpdateRequest struct {
	// Proofs lists the versions to sign again.
	Proofs []RestPluginVersionProofsUpdateItem `json:"proofs"`
}

// RestPluginVersionProofsUpdate is the HTTP handler for the update-proofs endpoint. It responds 204 once each
// version of the body holds its new proof, with the ID of the key of the request.
//
// The route verifies its caller, an API key, before this handler runs, and admits no request without one.
// The handler reads the ID of that key from the request's context, and no user.
type RestPluginVersionProofsUpdate struct {
	service RestPluginVersionProofsUpdateService
	logger  logging.Log
}

func NewRestPluginVersionProofsUpdate(
	service RestPluginVersionProofsUpdateService, logger logging.Log,
) *RestPluginVersionProofsUpdate {
	return &RestPluginVersionProofsUpdate{service: service, logger: logger}
}

func (handler *RestPluginVersionProofsUpdate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer().Start(r.Context(), "rest.PluginVersionProofsUpdate")
	defer span.End()

	var request RestPluginVersionProofsUpdateRequest

	err := httpf.DecodeClosedJSON(r.Body, &request)
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, decodeErrors, err)

		return
	}

	// The service refuses a request without a key, which the route never hands over.
	apiKeyID, _ := servicejsonkeys.RequestAPIKey(ctx)

	err = handler.service.Exec(ctx, &core.PluginVersionProofsUpdateRequest{
		Proofs: lo.Map(
			request.Proofs,
			func(item RestPluginVersionProofsUpdateItem, _ int) core.PluginVersionProofsUpdateItem {
				return core.PluginVersionProofsUpdateItem(item)
			},
		),
		APIKeyID: apiKeyID,
	})
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, pluginErrors, tagField(err))

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
