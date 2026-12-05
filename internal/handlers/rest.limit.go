package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	serviceauthentication "github.com/a-novel/service-authentication/v2/pkg/go"
	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/httpf"

	"github.com/a-novel/service-narrative-engine/v2/internal/config"
)

// RestLimits are the limits on routes that cost more than the router's standard rate covers. Mount each
// after the auth middleware, with chi's With, so a signed-in caller counts as its user.
type RestLimits struct {
	// DocumentWrite caps each caller's writes of a document: the content of an instance, or its links. It
	// names what a route writes, so every route that writes a document mounts it, and each counts on a budget
	// of its own.
	DocumentWrite func(http.Handler) http.Handler
	// PluginVersionWrite caps the versions each API key publishes, within a short window and a long one. Mount
	// it after the publisher gate, which verifies the key of the request: a request the gate refuses spends
	// nothing of a key's budget. A request no key signed, which only a local stack takes, passes uncounted.
	PluginVersionWrite func(http.Handler) http.Handler
	// PluginMessagesWrite caps the writes of translations each API key sends, as PluginVersionWrite caps its
	// publications, on windows of its own.
	PluginMessagesWrite func(http.Handler) http.Handler
	// PluginProofsWrite caps the requests each API key sends to sign versions again, as PluginVersionWrite
	// caps its publications, on windows of its own.
	PluginProofsWrite func(http.Handler) http.Handler
	// PluginChecksumsRead caps the pages of checksums each API key reads, within one window. Mount it after
	// the publisher gate, as PluginVersionWrite. A request no key signed passes uncounted.
	PluginChecksumsRead func(http.Handler) http.Handler
}

// NewRestLimits builds the configured policies. The REST config may turn the rates off for test stacks.
func NewRestLimits(rest httpf.ServerConfig, policies config.Limits) RestLimits {
	limits := httpf.NewLimits(rest)

	documentWrite := limits.By(policies.RateLimitDocumentWrite, serviceauthentication.CallerKey)

	versionWriteBurst := limits.By(policies.RateLimitPluginVersionWriteBurst, servicejsonkeys.APIKeyKey)
	versionWrite := limits.By(policies.RateLimitPluginVersionWrite, servicejsonkeys.APIKeyKey)
	messagesWriteBurst := limits.By(policies.RateLimitPluginMessagesWriteBurst, servicejsonkeys.APIKeyKey)
	messagesWrite := limits.By(policies.RateLimitPluginMessagesWrite, servicejsonkeys.APIKeyKey)
	proofsWriteBurst := limits.By(policies.RateLimitPluginProofsWriteBurst, servicejsonkeys.APIKeyKey)
	proofsWrite := limits.By(policies.RateLimitPluginProofsWrite, servicejsonkeys.APIKeyKey)
	checksumsRead := limits.By(policies.RateLimitPluginChecksumsRead, servicejsonkeys.APIKeyKey)

	// signedOnly counts a request on each limit, in order, only when an API key signed it.
	signedOnly := func(chain ...func(http.Handler) http.Handler) func(http.Handler) http.Handler {
		return middleware.Maybe(chi.Chain(chain...).Handler, servicejsonkeys.SignedByAPIKey)
	}

	return RestLimits{
		DocumentWrite:       documentWrite,
		PluginVersionWrite:  signedOnly(versionWriteBurst, versionWrite),
		PluginMessagesWrite: signedOnly(messagesWriteBurst, messagesWrite),
		PluginProofsWrite:   signedOnly(proofsWriteBurst, proofsWrite),
		PluginChecksumsRead: signedOnly(checksumsRead),
	}
}
