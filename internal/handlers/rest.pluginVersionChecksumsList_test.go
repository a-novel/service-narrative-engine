package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	"github.com/a-novel/service-narrative-engine/v2/internal/handlers"
	handlersmocks "github.com/a-novel/service-narrative-engine/v2/internal/handlers/mocks"
)

func TestRestPluginVersionChecksumsList(t *testing.T) {
	t.Parallel()

	const target = "/v1/plugin/versions/checksums?limit=10&offset=20"

	publishedAt := time.Date(2026, 11, 19, 8, 15, 30, 0, time.UTC)

	paged := &core.PluginVersionChecksumsListRequest{Limit: 10, Offset: 20}

	testCases := []struct {
		name string

		target string

		// serviceRequest is the read the handler asks the service for. The service is not called when it is
		// nil.
		serviceRequest *core.PluginVersionChecksumsListRequest
		serviceMock    serviceMock[*core.PluginVersionChecksumsPage]

		expectStatus   int
		expectResponse any
	}{
		{
			// A version published without a key carries no key, and one without a migration no checksum of
			// one.
			name: "Success",

			target: target,

			serviceRequest: paged,
			serviceMock: serviceMock[*core.PluginVersionChecksumsPage]{resp: &core.PluginVersionChecksumsPage{
				Versions: []*core.PluginVersionChecksums{
					{Plugin: "timeline", Version: "2.0.0-dev.1", UIChecksum: "timeline ui", PublishedAt: publishedAt},
					{
						Plugin: "scenes-composer", Version: "1.10.0",
						UIChecksum: "composer ui", MigrationChecksum: new("composer migration"),
						APIKeyID: new("publisher-key"), PublishedAt: publishedAt,
					},
				},
				Total: 25,
			}},

			expectStatus: http.StatusOK,
			expectResponse: map[string]any{
				"versions": []any{
					map[string]any{
						"plugin": "timeline", "version": "2.0.0-dev.1", "uiChecksum": "timeline ui",
						"publishedAt": "2026-11-19T08:15:30Z",
					},
					map[string]any{
						"plugin": "scenes-composer", "version": "1.10.0",
						"uiChecksum": "composer ui", "migrationChecksum": "composer migration",
						"apiKeyID": "publisher-key", "publishedAt": "2026-11-19T08:15:30Z",
					},
				},
				"total": 25.0,
			},
		},
		{
			name: "Success/Empty",

			target: target,

			serviceRequest: paged,
			serviceMock: serviceMock[*core.PluginVersionChecksumsPage]{
				resp: &core.PluginVersionChecksumsPage{Versions: []*core.PluginVersionChecksums{}},
			},

			expectStatus:   http.StatusOK,
			expectResponse: map[string]any{"versions": []any{}, "total": 0.0},
		},
		{
			// The service gives a request without a limit its default page.
			name: "Success/NoQuery",

			target: "/v1/plugin/versions/checksums",

			serviceRequest: &core.PluginVersionChecksumsListRequest{},
			serviceMock: serviceMock[*core.PluginVersionChecksumsPage]{
				resp: &core.PluginVersionChecksumsPage{Versions: []*core.PluginVersionChecksums{}},
			},

			expectStatus:   http.StatusOK,
			expectResponse: map[string]any{"versions": []any{}, "total": 0.0},
		},
		{
			name: "Error/MalformedRequest",

			target: "/v1/plugin/versions/checksums?limit=ten",

			expectStatus: http.StatusBadRequest,
		},
		{
			// Wiring case: a sentinel only pluginErrors holds, to prove the handler uses that map (see
			// CONTRIBUTING, "Handler tests"), though the route never produces it.
			name: "Error/VersionNotFound",

			target: target,

			serviceRequest: paged,
			serviceMock:    serviceMock[*core.PluginVersionChecksumsPage]{err: core.ErrPluginVersionNotFound},

			expectStatus: http.StatusNotFound,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := handlersmocks.NewMockRestPluginVersionChecksumsListService(t)

			if testCase.serviceRequest != nil {
				service.EXPECT().
					Exec(mock.Anything, testCase.serviceRequest).
					Return(testCase.serviceMock.resp, testCase.serviceMock.err)
			}

			// The route verifies its publisher before the handler, which reads no user.
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, testCase.target, nil)

			w := httptest.NewRecorder()
			handlers.NewRestPluginVersionChecksumsList(service, configtest.Logger).ServeHTTP(w, request)

			requireResponse(t, w.Result(), testCase.expectStatus, testCase.expectResponse)
		})
	}
}
