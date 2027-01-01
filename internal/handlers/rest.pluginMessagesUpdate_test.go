package handlers_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
	"github.com/a-novel/service-json-keys/v2/pkg/go/servicejsonkeystest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config"
	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	"github.com/a-novel/service-narrative-engine/v2/internal/handlers"
	handlersmocks "github.com/a-novel/service-narrative-engine/v2/internal/handlers/mocks"
)

func TestRestPluginMessagesUpdate(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	const (
		messages = `{"exports": {"scenes": "Scenes"}}`

		english = `"en": {"title": "Scenes Composer", "description": "Lays a story out.", "messages": ` + messages + `}`
		french  = `"fr": {"title": "Compositeur", "description": "Découpe une histoire.", "messages": ` + messages + `}`

		whole = `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `, ` + french + `}}`

		purpose = servicejsonkeys.APIKeyPurposePublishNarrativeEnginePlugin
	)

	// The route's gate, as a local stack mounts it: it authenticates a request that carries a request token,
	// and takes one that carries none.
	key := servicejsonkeystest.NewAPIKey(t, purpose)

	withAPIKey, err := servicejsonkeys.NewAPIKeyHandler(
		servicejsonkeystest.APIKeys{key}, config.PermissionsConfigDefault.APIKeyPermissions,
		servicejsonkeys.APIKeyGateConfig{TokenOptional: true}, configtest.Logger,
	)
	require.NoError(t, err)

	// The request token of the whole body, in the scope of the route.
	wholeClaims := key.RequestClaims([]byte(whole))
	wholeClaims["scope"] = config.PermissionPluginMessagesWrite
	wholeToken := key.Sign(t, servicejsonkeystest.TypRequestToken, wholeClaims)

	// The translations the handler asks the service to store for the whole body.
	translated := &core.PluginMessagesUpdateRequest{
		Plugin: "scenes-composer", Version: "1.10.0",
		Languages: map[string]core.PluginTranslation{
			"en": {Title: "Scenes Composer", Description: "Lays a story out.", Messages: []byte(messages)},
			"fr": {Title: "Compositeur", Description: "Découpe une histoire.", Messages: []byte(messages)},
		},
	}

	// The same write under the request token of the body, which the service orders by the token's iat.
	signedTranslated := *translated
	signedTranslated.IssuedAt = time.Unix(wholeClaims["iat"].(int64), 0)

	testCases := []struct {
		name string

		body string
		// token is the request token the request carries as a Bearer token, none when empty.
		token string

		// serviceRequest is the write the handler asks the service for. The service is not called when it is
		// nil.
		serviceRequest *core.PluginMessagesUpdateRequest
		serviceErr     error

		expectStatus   int
		expectResponse any
	}{
		{
			name: "Success",

			body: whole,

			serviceRequest: translated,

			expectStatus: http.StatusNoContent,
		},
		{
			name: "Success/APIKey",

			body:  whole,
			token: wholeToken,

			serviceRequest: &signedTranslated,

			expectStatus: http.StatusNoContent,
		},
		{
			// The service decides what a write lacks: the handler hands over what the body holds.
			name: "Success/EmptyBody",

			body: `{}`,

			serviceRequest: &core.PluginMessagesUpdateRequest{Languages: map[string]core.PluginTranslation{}},
			serviceErr:     core.ErrInvalidRequest,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "Error/MalformedRequest",

			body: `{"plugin": "scenes-composer",`,

			expectStatus: http.StatusBadRequest,
		},
		{
			// The body is closed: a member the registry does not know, in another case, or sent twice reaches no
			// service.
			name: "Error/UnknownMember",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `}, "proof": "a.b.c"}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/MemberOtherCase",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `}, "Languages": {}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMember",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `}, "languages": {}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMemberEscaped",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `}, "l\u0061nguages": {}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedLanguage",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `, "en": {}}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMemberOfLanguage",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {
				"en": {"title": "Scenes Composer", "description": "a", "messages": {}, "messages": {}}
			}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			// A document the database would not store as it is names its field and the rule it broke.
			name: "Error/InvalidDocument",

			body: whole,

			serviceRequest: translated,
			serviceErr:     &core.FieldError{Path: "languages[fr].messages", Rule: "nonul"},

			expectStatus:   http.StatusUnprocessableEntity,
			expectResponse: invalidFieldsProblem(map[string]any{"languages[fr].messages": "nonul"}),
		},
		{
			// Wiring case: a sentinel only pluginErrors holds, to prove the handler uses that map (see
			// CONTRIBUTING, "Handler tests"). It is also what this route answers for a version the registry
			// lacks.
			name: "Error/VersionNotFound",

			body: whole,

			serviceRequest: translated,
			serviceErr:     core.ErrPluginVersionNotFound,

			expectStatus: http.StatusNotFound,
		},
		{
			name: "Error/Internal",

			body: whole,

			serviceRequest: translated,
			serviceErr:     errFoo,

			expectStatus: http.StatusInternalServerError,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := handlersmocks.NewMockRestPluginMessagesUpdateService(t)

			if testCase.serviceRequest != nil {
				service.EXPECT().Exec(mock.Anything, testCase.serviceRequest).Return(testCase.serviceErr)
			}

			// The route verifies its publisher before the handler, which reads the iat of its token and no user.
			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPut, "/v1/plugin/version/messages", strings.NewReader(testCase.body),
			)

			if testCase.token != "" {
				request.Header.Set("Authorization", "Bearer "+testCase.token)
			}

			router := chi.NewRouter()
			withAPIKey(router, config.PermissionPluginMessagesWrite).Put(
				"/v1/plugin/version/messages", handlers.NewRestPluginMessagesUpdate(service, configtest.Logger).ServeHTTP,
			)

			w := httptest.NewRecorder()
			router.ServeHTTP(w, request)

			response := w.Result()

			if testCase.expectStatus == http.StatusNoContent {
				body, err := io.ReadAll(response.Body)
				require.NoError(t, errors.Join(err, response.Body.Close()))
				require.Empty(t, body)
			}

			requireResponse(t, response, testCase.expectStatus, testCase.expectResponse)
		})
	}
}
