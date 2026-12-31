package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/logging"
	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
)

// RestPluginVersionPublishService is the core operation [RestPluginVersionPublish] delegates to.
type RestPluginVersionPublishService interface {
	Exec(ctx context.Context, request *core.PluginVersionPublishRequest) error
}

// RestPluginVersionPublishRequest is the JSON body the publish-version endpoint accepts: one whole version of
// a plugin.
//
// The body is closed. A version is published once, so a member the registry does not know yet would be lost
// for good if it were dropped in silence. The handler refuses the body instead.
type RestPluginVersionPublishRequest struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`

	// Schema is the JSON Schema the content of an instance follows.
	Schema json.RawMessage `json:"schema"`
	// Exports holds the lists of linkable items an instance exposes, by name.
	Exports json.RawMessage `json:"exports"`
	// Links holds the rules that derive dynamic links from the content of an instance, by relationship. Nil when
	// the version declares none.
	Links json.RawMessage `json:"links"`
	// UI is the source of the JavaScript module that renders the plugin.
	UI string `json:"ui"`
	// Migration is the source of the JavaScript module that brings content from the previous version to this
	// one. Nil when the version needs none.
	Migration *string `json:"migration"`

	// Languages holds the translations of the version by language, a BCP 47 tag in its canonical spelling.
	Languages map[string]PluginTranslation `json:"languages"`

	// Proof is the token the API key of the request signed for the version, a compact JWT of type
	// "proof+jwt". Empty when no key authenticated the request.
	Proof string `json:"proof"`
}

// RestPluginVersionPublish is the HTTP handler for the publish-version endpoint. It responds 201 with no
// body and a Location naming the read of the version's manifest (RFC 9110 §15.3.2).
//
// The route verifies its caller, an API key, before this handler runs. The handler reads the ID of that key
// and the "iat" of the request token from the request's context, and no user.
type RestPluginVersionPublish struct {
	service RestPluginVersionPublishService
	logger  logging.Log
}

func NewRestPluginVersionPublish(
	service RestPluginVersionPublishService, logger logging.Log,
) *RestPluginVersionPublish {
	return &RestPluginVersionPublish{service: service, logger: logger}
}

func (handler *RestPluginVersionPublish) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer().Start(r.Context(), "rest.PluginVersionPublish")
	defer span.End()

	var request RestPluginVersionPublishRequest

	err := httpf.DecodeClosedJSON(r.Body, &request)
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, decodeErrors, err)

		return
	}

	// The key and the iat are absent for a request the route took without a token, as a local stack does.
	apiKeyID, _ := servicejsonkeys.RequestAPIKey(ctx)
	issuedAt, _ := servicejsonkeys.RequestTokenIssuedAt(ctx)

	serviceRequest := &core.PluginVersionPublishRequest{
		Plugin:    request.Plugin,
		Version:   request.Version,
		Schema:    request.Schema,
		Exports:   request.Exports,
		Links:     request.Links,
		UI:        []byte(request.UI),
		Languages: loadPluginTranslations(request.Languages),
		Proof:     request.Proof,
		APIKeyID:  apiKeyID,
		IssuedAt:  issuedAt,
	}

	if request.Migration != nil {
		serviceRequest.Migration = []byte(*request.Migration)
	}

	err = handler.service.Exec(ctx, serviceRequest)
	if err != nil {
		httpf.HandleError(ctx, handler.logger, w, span, pluginErrors, tagField(err))

		return
	}

	location := url.Values{"plugin": {request.Plugin}, "version": {request.Version}}

	w.Header().Set("Location", "/v1/plugin/version?"+location.Encode())
	w.WriteHeader(http.StatusCreated)
}
