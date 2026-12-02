package handlers_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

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
	)

	// The translations the handler asks the service to store for the whole body.
	translated := &core.PluginMessagesUpdateRequest{
		Plugin: "scenes-composer", Version: "1.10.0",
		Languages: map[string]core.PluginTranslation{
			"en": {Title: "Scenes Composer", Description: "Lays a story out.", Messages: []byte(messages)},
			"fr": {Title: "Compositeur", Description: "Découpe une histoire.", Messages: []byte(messages)},
		},
	}

	testCases := []struct {
		name string

		body string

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
			// RestPluginVersionPublish covers each refusal of a closed body. This proves that the route decodes
			// one: a member the registry does not know reaches no service.
			name: "Error/UnknownMember",

			body: `{"plugin": "scenes-composer", "version": "1.10.0", "languages": {` + english + `}, "proof": "a.b.c"}`,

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

			// The route verifies its publisher before the handler, which reads no user and no key.
			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPut, "/v1/plugin/version/messages", strings.NewReader(testCase.body),
			)

			w := httptest.NewRecorder()
			handlers.NewRestPluginMessagesUpdate(service, configtest.Logger).ServeHTTP(w, request)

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
