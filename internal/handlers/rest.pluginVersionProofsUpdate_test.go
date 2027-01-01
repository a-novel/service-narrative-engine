package handlers_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

func TestRestPluginVersionProofsUpdate(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	const (
		composer = `{"plugin": "scenes-composer", "version": "1.10.0", "proof": "header.composer.signature"}`
		timeline = `{"plugin": "timeline", "version": "2.0.0-dev.1", "proof": "header.timeline.signature"}`

		whole = `{"proofs": [` + composer + `, ` + timeline + `]}`

		purpose = servicejsonkeys.APIKeyPurposePublishNarrativeEnginePlugin
	)

	// The route's gate, as every stack mounts it: it admits no request without a request token.
	key := servicejsonkeystest.NewAPIKey(t, purpose)

	withAPIKey, err := servicejsonkeys.NewAPIKeyHandler(
		servicejsonkeystest.APIKeys{key}, config.PermissionsConfigDefault.APIKeyPermissions,
		servicejsonkeys.APIKeyGateConfig{}, configtest.Logger,
	)
	require.NoError(t, err)

	// The proofs the handler asks the service to store for the whole body, with the ID of the key that
	// authenticated the request.
	signedAgain := &core.PluginVersionProofsUpdateRequest{
		Proofs: []core.PluginVersionProofsUpdateItem{
			{Plugin: "scenes-composer", Version: "1.10.0", Proof: "header.composer.signature"},
			{Plugin: "timeline", Version: "2.0.0-dev.1", Proof: "header.timeline.signature"},
		},
		APIKeyID: key.ID,
	}

	testCases := []struct {
		name string

		body string

		// serviceRequest is the write the handler asks the service for. The service is not called when it is
		// nil.
		serviceRequest *core.PluginVersionProofsUpdateRequest
		serviceErr     error

		expectStatus   int
		expectResponse any
	}{
		{
			name: "Success",

			body: whole,

			serviceRequest: signedAgain,

			expectStatus: http.StatusNoContent,
		},
		{
			// The service decides what a write lacks: the handler hands over what the body holds.
			name: "Success/EmptyBody",

			body: `{}`,

			serviceRequest: &core.PluginVersionProofsUpdateRequest{
				Proofs: []core.PluginVersionProofsUpdateItem{}, APIKeyID: key.ID,
			},
			serviceErr: core.ErrInvalidRequest,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "Error/MalformedRequest",

			body: `{"proofs": [`,

			expectStatus: http.StatusBadRequest,
		},
		{
			// The body is closed: a member the registry does not know, in another case, or sent twice reaches no
			// service.
			name: "Error/UnknownMember",

			body: `{"proofs": [{"plugin": "timeline", "version": "2.0.0-dev.1", "proof": "a.b.c", "apiKeyID": "other"}]}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/MemberOtherCase",

			body: `{"proofs": [` + timeline + `], "Proofs": []}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMember",

			body: `{"proofs": [` + timeline + `], "proofs": []}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMemberEscaped",

			body: `{"proofs": [` + timeline + `], "pr\u006fofs": []}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/RepeatedMemberOfProof",

			body: `{"proofs": [{"plugin": "timeline", "version": "2.0.0-dev.1", "proof": "a.b.c", "proof": "d.e.f"}]}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			// A refused place of the list names itself and the rule it broke.
			name: "Error/InvalidPlace",

			body: whole,

			serviceRequest: signedAgain,
			serviceErr:     &core.FieldError{Path: "proofs[1].proof", Rule: "pluginproof"},

			expectStatus:   http.StatusUnprocessableEntity,
			expectResponse: invalidFieldsProblem(map[string]any{"proofs[1].proof": "pluginproof"}),
		},
		{
			// Wiring case: a sentinel only pluginErrors holds, to prove the handler uses that map (see
			// CONTRIBUTING, "Handler tests"), though the route never produces it.
			name: "Error/VersionNotFound",

			body: whole,

			serviceRequest: signedAgain,
			serviceErr:     core.ErrPluginVersionNotFound,

			expectStatus: http.StatusNotFound,
		},
		{
			name: "Error/Internal",

			body: whole,

			serviceRequest: signedAgain,
			serviceErr:     errFoo,

			expectStatus: http.StatusInternalServerError,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := handlersmocks.NewMockRestPluginVersionProofsUpdateService(t)

			if testCase.serviceRequest != nil {
				service.EXPECT().Exec(mock.Anything, testCase.serviceRequest).Return(testCase.serviceErr)
			}

			// The route verifies its publisher before the handler, which reads the ID of its key and no user.
			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPut, "/v1/plugin/versions/proofs", strings.NewReader(testCase.body),
			)

			claims := key.RequestClaims([]byte(testCase.body))
			claims["scope"] = config.PermissionPluginProofsWrite
			request.Header.Set("Authorization", "Bearer "+key.Sign(t, servicejsonkeystest.TypRequestToken, claims))

			router := chi.NewRouter()
			withAPIKey(router, config.PermissionPluginProofsWrite).Put(
				"/v1/plugin/versions/proofs", handlers.NewRestPluginVersionProofsUpdate(service, configtest.Logger).ServeHTTP,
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
