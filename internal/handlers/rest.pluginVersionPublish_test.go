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
	"github.com/go-playground/validator/v10"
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

func TestRestPluginVersionPublish(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	const (
		schema   = `{"type": "object", "default": {"beats": []}}`
		exports  = `{"scenes": {"name": "exports.scenes", "select": "$.beats[*]", "id": "/id", "label": "/title"}}`
		links    = `{"order": {"rule": "sequence", "steps": {"select": "$.beats[*]", "id": "/id", "target": "scenes"}}}`
		messages = `{"exports": {"scenes": "Scenes"}}`
		ui       = "export default { mount() {} };"
		migrate  = "export default (content) => ({ migrated: content });"

		english = `"en": {"title": "Scenes Composer", "description": "Lays a story out.", "messages": ` + messages + `}`
		french  = `"fr": {"title": "Compositeur", "description": "Découpe une histoire.", "messages": ` + messages + `}`

		// The members every version carries, before its migration and its languages.
		version = `"plugin": "scenes-composer", "version": "1.10.0", "schema": ` + schema + `, "exports": ` + exports +
			`, "ui": "` + ui + `"`

		loose = `{"order": 1, "order": {"\ud83d": "` + "\xff" + `"}}`

		proof   = "header.claims.signature"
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

	// published returns the version the handler asks the service for, changed by change.
	published := func(change func(request *core.PluginVersionPublishRequest)) *core.PluginVersionPublishRequest {
		request := &core.PluginVersionPublishRequest{
			Plugin: "scenes-composer", Version: "1.10.0", Schema: []byte(schema), Exports: []byte(exports),
			UI: []byte(ui), Migration: []byte(migrate),
			Languages: map[string]core.PluginTranslation{
				"en": {Title: "Scenes Composer", Description: "Lays a story out.", Messages: []byte(messages)},
				"fr": {Title: "Compositeur", Description: "Découpe une histoire.", Messages: []byte(messages)},
			},
		}
		change(request)

		return request
	}

	// A request whose English lacks its title, as the service's validator reports it: under the name of the
	// request's type, which the refusal leaves out.
	type refusedLanguage struct {
		Title string `validate:"required"`
	}

	type refusedRequest struct {
		Languages map[string]refusedLanguage `validate:"dive"`
	}

	untitled := refusedRequest{Languages: map[string]refusedLanguage{"en": {}}}

	whole := `{` + version + `, "migration": "` + migrate + `", "languages": {` + english + `, ` + french + `}}`
	proven := `{` + version + `, "migration": "` + migrate + `", "languages": {` + english + `, ` + french +
		`}, "proof": "` + proof + `"}`

	// The request token of the proven version, in the scope of the route. Its iat reaches the service.
	provenClaims := key.RequestClaims([]byte(proven))
	provenClaims["scope"] = config.PermissionPluginPublish
	provenToken := key.Sign(t, servicejsonkeystest.TypRequestToken, provenClaims)

	type publishCase struct {
		name string

		body string
		// token is the request token the request carries as a Bearer token, none when empty.
		token string
		// bodyLimit caps the body the handler reads, as the route's limit does. Zero leaves it uncapped.
		bodyLimit int64

		// serviceRequest is the version the handler asks the service for. The service is not called when it is
		// nil.
		serviceRequest *core.PluginVersionPublishRequest
		serviceErr     error

		expectStatus   int
		expectLocation string
		expectResponse any
	}

	testCases := []publishCase{
		{
			name: "Success",

			body: whole,

			serviceRequest: published(func(*core.PluginVersionPublishRequest) {}),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			// The service receives the proof of the body, and the ID of the key that authenticated the request
			// with the iat of its token, the first write of the version's translations.
			name: "Success/APIKey",

			body:  proven,
			token: provenToken,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) {
				request.Proof, request.APIKeyID = proof, key.ID
				request.IssuedAt = time.Unix(provenClaims["iat"].(int64), 0)
			}),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			// A version without a migration carries no migration member.
			name: "Success/NoMigration",

			body: `{` + version + `, "languages": {` + english + `, ` + french + `}}`,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) { request.Migration = nil }),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			// An empty migration is not an absent one: the service refuses it.
			name: "Success/EmptyMigration",

			body: `{` + version + `, "migration": "", "languages": {` + english + `, ` + french + `}}`,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) { request.Migration = []byte{} }),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			name: "Success/Links",

			body: `{` + version + `, "links": ` + links + `, "migration": "` + migrate + `", "languages": {` + english +
				`, ` + french + `}}`,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) { request.Links = []byte(links) }),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			// A document of the body keeps its own rules, which the service holds it to: here a name that appears
			// twice, half of a surrogate pair, and a string that is not UTF-8.
			name: "Success/DocumentOfItsOwnRules",

			body: `{` + version + `, "links": ` + loose + `, "migration": "` + migrate + `", "languages": {` + english +
				`, ` + french + `}}`,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) { request.Links = []byte(loose) }),

			expectStatus:   http.StatusCreated,
			expectLocation: "/v1/plugin/version?plugin=scenes-composer&version=1.10.0",
		},
		{
			// Null rules are not absent ones: the service refuses them.
			name: "Error/NullLinks",

			body: `{` + version + `, "links": null, "migration": "` + migrate + `", "languages": {` + english + `, ` +
				french + `}}`,

			serviceRequest: published(func(request *core.PluginVersionPublishRequest) { request.Links = []byte("null") }),
			serviceErr:     &core.FieldError{Path: "links", Rule: "pluginlinks"},

			expectStatus:   http.StatusUnprocessableEntity,
			expectResponse: invalidFieldsProblem(map[string]any{"links": "pluginlinks"}),
		},
		{
			// The service decides what a version lacks: the handler hands over what the body holds.
			name: "Success/EmptyBody",

			body: `{}`,

			serviceRequest: &core.PluginVersionPublishRequest{
				UI: []byte{}, Languages: map[string]core.PluginTranslation{},
			},
			serviceErr: core.ErrInvalidRequest,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "Error/MalformedRequest",

			body: `{"plugin": "scenes-composer",`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/ModuleNotAString",

			body: `{` + version + `, "migration": {"source": "export default 1;"}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			// A version is published once, so a member the registry does not know is refused: stored without
			// it, the version would lack it for good. Nothing reaches the service.
			name: "Error/UnknownMember",

			body: `{` + version + `, "languages": {` + english + `}, "aiSchema": {"type": "object"}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/UnknownMemberOfALanguage",

			body: `{` + version + `, "languages": {"en": {"title": "Scenes Composer", "description": "Lays a story ` +
				`out.", "messages": ` + messages + `, "tagline": "Scene by scene."}}}`,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/TwoValues",

			body: whole + whole,

			expectStatus: http.StatusBadRequest,
		},
		{
			name: "Error/BodyTooLarge",

			body:      whole,
			bodyLimit: int64(len(whole)) - 1,

			expectStatus: http.StatusRequestEntityTooLarge,
		},
		{
			// A refused version names the field that breaks a rule, by its path in the body.
			name: "Error/InvalidFields",

			body: whole,

			serviceRequest: published(func(*core.PluginVersionPublishRequest) {}),
			serviceErr:     errors.Join(validator.New().Struct(&untitled), core.ErrInvalidRequest),

			expectStatus:   http.StatusUnprocessableEntity,
			expectResponse: invalidFieldsProblem(map[string]any{"languages[en].title": "required"}),
		},
		{
			// A document the database would not store as it is names its field and the rule it broke, and so
			// does a proof that does not vouch for the version.
			name: "Error/InvalidDocument",

			body: whole,

			serviceRequest: published(func(*core.PluginVersionPublishRequest) {}),
			serviceErr:     &core.FieldError{Path: "languages[en].messages", Rule: "maxbytes"},

			expectStatus:   http.StatusUnprocessableEntity,
			expectResponse: invalidFieldsProblem(map[string]any{"languages[en].messages": "maxbytes"}),
		},
		{
			// Wiring case: a sentinel only pluginErrors holds, to prove the handler uses that map (see
			// CONTRIBUTING, "Handler tests"). It is also what this route answers for a version the registry
			// holds.
			name: "Error/VersionExists",

			body: whole,

			serviceRequest: published(func(*core.PluginVersionPublishRequest) {}),
			serviceErr:     core.ErrPluginVersionExists,

			expectStatus: http.StatusConflict,
		},
		{
			name: "Error/Internal",

			body: whole,

			serviceRequest: published(func(*core.PluginVersionPublishRequest) {}),
			serviceErr:     errFoo,

			expectStatus: http.StatusInternalServerError,
		},
	}

	// A member of the body is spelled exactly and appears once. Another spelling or a second value would take the place
	// of the first in silence, and nothing reaches the service.
	for name, members := range map[string]string{
		"OtherCase":      `"links": ` + links + `, "Links": {}`,
		"OtherCaseAlone": `"Links": ` + links,
		"Repeated":       `"links": ` + links + `, "links": {}`,
		"RepeatedAsIs":   `"links": ` + links + `, "links": ` + links,
		// An escape spells the same name.
		"RepeatedEscaped": `"links": ` + links + `, "l\u0069nks": {}`,
		"RepeatedText":    `"ui": "export default {};"`,
		"RepeatedNull":    `"migration": "` + migrate + `", "migration": null`,
		"RepeatedObject":  `"languages": {}`,
	} {
		testCases = append(testCases, publishCase{
			name:         "Error/Member/" + name,
			body:         `{` + version + `, "languages": {` + english + `}, ` + members + `}`,
			expectStatus: http.StatusBadRequest,
		})
	}

	for name, languages := range map[string]string{
		"Repeated":         english + `, ` + english,
		"RepeatedEscaped":  english + `, "\u0065n": {}`,
		"RepeatedMember":   `"en": {"title": "Scenes Composer", "description": "a", "messages": {}, "title": "Composer"}`,
		"RepeatedMessages": `"en": {"title": "Scenes Composer", "description": "a", "messages": {}, "messages": {}}`,
		"OtherCaseMember":  `"en": {"title": "Scenes Composer", "description": "a", "messages": {}, "Title": "Composer"}`,
	} {
		testCases = append(testCases, publishCase{
			name:         "Error/Language/" + name,
			body:         `{` + version + `, "languages": {` + languages + `}}`,
			expectStatus: http.StatusBadRequest,
		})
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := handlersmocks.NewMockRestPluginVersionPublishService(t)

			if testCase.serviceRequest != nil {
				service.EXPECT().Exec(mock.Anything, testCase.serviceRequest).Return(testCase.serviceErr)
			}

			// The route verifies its publisher before the handler, which reads no user.
			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPost, "/v1/plugin/version", strings.NewReader(testCase.body),
			)

			if testCase.token != "" {
				request.Header.Set("Authorization", "Bearer "+testCase.token)
			}

			router := chi.NewRouter()
			withAPIKey(router, config.PermissionPluginPublish).
				Post("/v1/plugin/version", handlers.NewRestPluginVersionPublish(service, configtest.Logger).ServeHTTP)

			w := httptest.NewRecorder()
			if testCase.bodyLimit > 0 {
				request.Body = http.MaxBytesReader(w, request.Body, testCase.bodyLimit)
			}

			router.ServeHTTP(w, request)

			response := w.Result()
			require.Equal(t, testCase.expectLocation, response.Header.Get("Location"))

			if testCase.expectStatus == http.StatusCreated {
				body, err := io.ReadAll(response.Body)
				require.NoError(t, errors.Join(err, response.Body.Close()))
				require.Empty(t, body)
			}

			requireResponse(t, response, testCase.expectStatus, testCase.expectResponse)
		})
	}
}
