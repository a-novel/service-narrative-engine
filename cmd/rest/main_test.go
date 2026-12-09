package main

import (
	"cmp"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
	"github.com/a-novel/service-json-keys/v2/pkg/go/servicejsonkeystest"

	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/servicetoken"
	"github.com/a-novel-kit/golib/servicetoken/servicetokentest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config"
)

func TestNewRouter(t *testing.T) {
	t.Parallel()

	const (
		audience = "service-narrative-engine"
		caller   = "system:serviceaccount:agora:caller"
	)

	issuer := servicetokentest.NewIssuer(t)
	gated := servicetoken.Config{Issuer: issuer.URL, Audience: audience, Callers: []string{caller}}

	// The client connects lazily, so nothing listens at its address: the JSON Keys probe reports down.
	jsonKeysClient, err := servicejsonkeys.NewClient(
		"127.0.0.1:1", grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(jsonKeysClient.Close)

	// The test hands the router no database and no JSON Keys server, so a request the gate admits to
	// the health route answers that both are down.
	bothDown := `{"api:jsonKeys":{"status":"down"},"client:postgres":{"status":"down"}}`

	// The publish route, and a version the registry refuses whole. A request the publisher gate admits
	// answers that refusal, since the test hands the router no database to store a version in.
	const (
		publish = "/v1/plugin/version"
		version = `{}`
		purpose = servicejsonkeys.APIKeyPurposePublishNarrativeEnginePlugin
	)

	// The other routes a publisher calls. The two writes refuse the same body whole, and the list refuses a
	// page over its largest, so a request their gate admits answers that refusal too.
	const (
		messages  = "/v1/plugin/version/messages"
		proofs    = "/v1/plugin/versions/proofs"
		checksums = "/v1/plugin/versions/checksums?limit=501"
	)

	open := servicetoken.Config{IssuerOptional: true}
	serviceToken := issuer.Sign(t, issuer.Claims(caller, audience))

	// The API keys JSON Keys serves: the publisher's, one it deactivated, and one made for another purpose.
	// It serves no unknown key.
	key := servicejsonkeystest.NewAPIKey(t, purpose)
	unknownKey := servicejsonkeystest.NewAPIKey(t, purpose)
	deactivatedKey := servicejsonkeystest.NewAPIKey(t, purpose)
	deactivatedKey.Deactivated = true
	otherPurposeKey := servicejsonkeystest.NewAPIKey(t, "withdraw-narrative-engine-plugin")

	publisherKeys := servicejsonkeystest.WithAPIKeys(jsonKeysClient, key, deactivatedKey, otherPurposeKey)

	// bearer returns the Authorization header of a request whose token key signed for claims.
	bearer := func(key *servicejsonkeystest.APIKey, claims any) string {
		return "Bearer " + key.Sign(t, servicejsonkeystest.TypRequestToken, claims)
	}

	// signed returns the Authorization header of a request whose token key signed for body, in the scope of
	// permission, as a publisher signs the request of a route.
	signed := func(key *servicejsonkeystest.APIKey, body []byte, permission string) string {
		claims := key.RequestClaims(body)
		claims["scope"] = permission

		return bearer(key, claims)
	}

	// withdrawn returns the section apiKeys of the default permissions file, less permission, as the file
	// reads once it is taken out. The default stays whole.
	withdrawn := func(permission string) *servicejsonkeys.APIKeyPermissions {
		granted := slices.Clone(config.PermissionsConfigDefault.APIKeys[purpose].Permissions)

		return &servicejsonkeys.APIKeyPermissions{APIKeys: map[string]servicejsonkeys.APIKeyGrant{
			purpose: {Permissions: slices.DeleteFunc(granted, func(granted string) bool { return granted == permission })},
		}}
	}

	now := time.Now()

	// The claims of a request token whose five minutes ended an hour ago.
	expired := key.RequestClaims([]byte(version))
	expired["scope"] = config.PermissionPluginPublish
	expired["iat"] = now.Add(-time.Hour).Unix()
	expired["exp"] = now.Add(-time.Hour + servicejsonkeys.APIKeyRequestLifetime).Unix()

	// The claims of a user's access token, which JSON Keys signs with a key it serves as no API key.
	accessClaims := map[string]any{
		"userID": "00000000-0000-0000-0000-0000000000a1", "roles": []string{"auth:superadmin"},
		"iat": now.Unix(), "exp": now.Add(15 * time.Minute).Unix(),
	}

	testCases := []struct {
		name string

		serviceToken servicetoken.Config
		// maxItemSize caps the body of a route that writes one item, in bytes. The default cap stays when
		// it is zero.
		maxItemSize int64
		// checksumsRead caps the pages of checksums each API key reads. The default rate stays when it is
		// zero.
		checksumsRead httpf.Rate
		// apiKeys replaces the section apiKeys of the default permissions file when set.
		apiKeys *servicejsonkeys.APIKeyPermissions

		// method is the method of the request, GET when empty.
		method string
		target string
		body   string
		token  string
		// authorization is the Authorization header of the request, where a publisher sends its request
		// token.
		authorization string
		// requests is how many times the case sends its request, once when zero. The case checks the last
		// answer.
		requests int

		expectStatus int
		expectBody   string
		expectErr    error
	}{
		{
			// A caller's token passes the gate.
			name: "Success",

			serviceToken: gated,
			target:       "/v1/healthcheck",
			token:        serviceToken,

			expectStatus: http.StatusServiceUnavailable,
			expectBody:   bothDown,
		},
		{
			// The liveness probe passes the gate without a token.
			name: "Success/Ping",

			serviceToken: gated,
			target:       "/v1/ping",

			expectStatus: http.StatusOK,
			expectBody:   "pong",
		},
		{
			// A local stack opts out, and the request reaches the health route.
			name: "Success/IssuerOptional",

			serviceToken: servicetoken.Config{IssuerOptional: true},
			target:       "/v1/healthcheck",

			expectStatus: http.StatusServiceUnavailable,
			expectBody:   bothDown,
		},
		{
			// The health route carries no auth of its own, so the refusal can only come from the gate.
			name: "Error/Unauthenticated",

			serviceToken: gated,
			target:       "/v1/healthcheck",

			expectStatus: http.StatusUnauthorized,
		},
		{
			// The gate wraps the whole router: an unknown path is refused before the router answers 404,
			// so a gate mounted inside /v1 fails this case.
			name: "Error/UnknownPath",

			serviceToken: gated,
			target:       "/nowhere",

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A deployment that forgets the issuer stops at startup rather than admit every caller.
			name: "Error/IssuerRequired",

			expectErr: servicetoken.ErrIssuerRequired,
		},
		{
			// A request the publisher's API key signed for its body reaches the registry.
			name: "Success/Publisher",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			// A stack that runs without service tokens publishes without a key.
			name: "Success/Publisher/LocalStack",

			serviceToken: open,
			method:       http.MethodPost,
			target:       publish,
			body:         version,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			// Each refused publication below carries a caller's token, so its refusal comes from the
			// publisher gate.
			name: "Error/Publisher/NoToken",

			serviceToken: gated,
			method:       http.MethodPost,
			target:       publish,
			body:         version,
			token:        serviceToken,

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/UnknownKey",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(unknownKey, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/DeactivatedKey",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(deactivatedKey, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A key made for another purpose signs for that purpose alone.
			name: "Error/Publisher/OtherPurpose",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(otherPurposeKey, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Expired",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: bearer(key, expired),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// The token was signed for another body than the one the request carries.
			name: "Error/Publisher/OtherBody",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(`{"plugin": "other"}`), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A user's access token cannot publish, whatever its roles.
			name: "Error/Publisher/AccessToken",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: bearer(unknownKey, accessClaims),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A token that names no permission matches no route, as the tokens signed before the routes had one.
			name: "Error/Publisher/NoScope",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: bearer(key, key.RequestClaims([]byte(version))),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A token names the one route it was signed for: another route of the same key refuses it.
			name: "Error/Publisher/OtherScope",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginMessagesWrite),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// A permission taken out of the permissions file refuses its route to the key, whose token it still
			// authenticates.
			name: "Error/Publisher/PermissionWithdrawn",

			serviceToken:  gated,
			apiKeys:       withdrawn(config.PermissionPluginPublish),
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusForbidden,
		},
		{
			// The service token gate wraps the publish route too: a signed request still needs a caller's
			// token.
			name: "Error/Publisher/NoServiceToken",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			// The route reads its body under the cap of a route that writes one item.
			name: "Error/Publisher/BodyTooLarge",

			serviceToken:  gated,
			maxItemSize:   1,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusRequestEntityTooLarge,
		},
		{
			// The limit on the versions of a key comes after the publisher gate, which verifies that key: the
			// third version a key publishes within a minute is refused, whatever the first two answered.
			name: "Error/Publisher/TooManyVersions",

			serviceToken:  gated,
			method:        http.MethodPost,
			target:        publish,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),
			requests:      3,

			expectStatus: http.StatusTooManyRequests,
		},
		{
			// The route that replaces translations sits behind the publisher gate, as the publish route does.
			name: "Success/Publisher/Messages",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        messages,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginMessagesWrite),

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			// A stack that runs without service tokens replaces translations without a key.
			name: "Success/Publisher/Messages/LocalStack",

			serviceToken: open,
			method:       http.MethodPut,
			target:       messages,
			body:         version,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "Error/Publisher/Messages/NoToken",

			serviceToken: gated,
			method:       http.MethodPut,
			target:       messages,
			body:         version,
			token:        serviceToken,

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Messages/OtherScope",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        messages,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Messages/PermissionWithdrawn",

			serviceToken:  gated,
			apiKeys:       withdrawn(config.PermissionPluginMessagesWrite),
			method:        http.MethodPut,
			target:        messages,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginMessagesWrite),

			expectStatus: http.StatusForbidden,
		},
		{
			name: "Error/Publisher/Messages/BodyTooLarge",

			serviceToken:  gated,
			maxItemSize:   1,
			method:        http.MethodPut,
			target:        messages,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginMessagesWrite),

			expectStatus: http.StatusRequestEntityTooLarge,
		},
		{
			// The route counts the writes of a key on a limit of its own, after the gate.
			name: "Error/Publisher/Messages/TooManyWrites",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        messages,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginMessagesWrite),
			requests:      3,

			expectStatus: http.StatusTooManyRequests,
		},
		{
			name: "Success/Publisher/Proofs",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        proofs,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginProofsWrite),

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			// Signing versions again takes a key on every stack: one that runs without service tokens
			// refuses a request without a token too.
			name: "Error/Publisher/Proofs/LocalStack",

			serviceToken: open,
			method:       http.MethodPut,
			target:       proofs,
			body:         version,

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Proofs/NoToken",

			serviceToken: gated,
			method:       http.MethodPut,
			target:       proofs,
			body:         version,
			token:        serviceToken,

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Proofs/OtherScope",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        proofs,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Proofs/PermissionWithdrawn",

			serviceToken:  gated,
			apiKeys:       withdrawn(config.PermissionPluginProofsWrite),
			method:        http.MethodPut,
			target:        proofs,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginProofsWrite),

			expectStatus: http.StatusForbidden,
		},
		{
			name: "Error/Publisher/Proofs/BodyTooLarge",

			serviceToken:  gated,
			maxItemSize:   1,
			method:        http.MethodPut,
			target:        proofs,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginProofsWrite),

			expectStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name: "Error/Publisher/Proofs/TooManyWrites",

			serviceToken:  gated,
			method:        http.MethodPut,
			target:        proofs,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginProofsWrite),
			requests:      3,

			expectStatus: http.StatusTooManyRequests,
		},
		{
			// A read has no body, so its request token is signed for an empty one, which the gate takes.
			name: "Success/Publisher/Checksums",

			serviceToken:  gated,
			target:        checksums,
			token:         serviceToken,
			authorization: signed(key, nil, config.PermissionPluginChecksumsRead),

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			// A stack that runs without service tokens lists the checksums without a key.
			name: "Success/Publisher/Checksums/LocalStack",

			serviceToken: open,
			target:       checksums,

			expectStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "Error/Publisher/Checksums/NoToken",

			serviceToken: gated,
			target:       checksums,
			token:        serviceToken,

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Checksums/OtherScope",

			serviceToken:  gated,
			target:        checksums,
			token:         serviceToken,
			authorization: signed(key, nil, config.PermissionPluginPublish),

			expectStatus: http.StatusUnauthorized,
		},
		{
			name: "Error/Publisher/Checksums/PermissionWithdrawn",

			serviceToken:  gated,
			apiKeys:       withdrawn(config.PermissionPluginChecksumsRead),
			target:        checksums,
			token:         serviceToken,
			authorization: signed(key, nil, config.PermissionPluginChecksumsRead),

			expectStatus: http.StatusForbidden,
		},
		{
			// The gate holds the body of a request in memory, so the list reads one under the cap of a route
			// that writes one item, although a read sends none.
			name: "Error/Publisher/Checksums/BodyTooLarge",

			serviceToken:  gated,
			maxItemSize:   1,
			target:        checksums,
			body:          version,
			token:         serviceToken,
			authorization: signed(key, []byte(version), config.PermissionPluginChecksumsRead),

			expectStatus: http.StatusRequestEntityTooLarge,
		},
		{
			// The list counts the reads of a key on a limit of its own, after the gate. The case lowers it: a
			// burst past its default meets the rate of every route first.
			name: "Error/Publisher/Checksums/TooManyReads",

			serviceToken:  gated,
			checksumsRead: httpf.Rate{Requests: 2, Window: time.Minute},
			target:        checksums,
			token:         serviceToken,
			authorization: signed(key, nil, config.PermissionPluginChecksumsRead),
			requests:      3,

			expectStatus: http.StatusTooManyRequests,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.AppPresetDefault
			cfg.ServiceToken = testCase.serviceToken
			cfg.Limits.MaxItemRequestSize = cmp.Or(testCase.maxItemSize, cfg.Limits.MaxItemRequestSize)
			cfg.Limits.RateLimitPluginChecksumsRead = cmp.Or(
				testCase.checksumsRead, cfg.Limits.RateLimitPluginChecksumsRead,
			)

			if testCase.apiKeys != nil {
				cfg.Permissions.APIKeyPermissions = *testCase.apiKeys
			}

			router, err := newRouter(cfg, publisherKeys)
			require.ErrorIs(t, err, testCase.expectErr)

			if testCase.expectErr != nil {
				return
			}

			var w *httptest.ResponseRecorder

			for range max(testCase.requests, 1) {
				request := httptest.NewRequestWithContext(
					t.Context(), cmp.Or(testCase.method, http.MethodGet), testCase.target,
					strings.NewReader(testCase.body),
				)
				if testCase.token != "" {
					request.Header.Set(servicetoken.Header, testCase.token)
				}

				if testCase.authorization != "" {
					request.Header.Set("Authorization", testCase.authorization)
				}

				w = httptest.NewRecorder()
				router.ServeHTTP(w, request)
			}

			require.Equal(t, testCase.expectStatus, w.Code)

			if testCase.expectBody != "" {
				require.Equal(t, testCase.expectBody, strings.TrimSpace(w.Body.String()))
			}
		})
	}
}
