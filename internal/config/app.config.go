package config

import (
	"time"

	"github.com/a-novel-kit/golib/grpcf"
	"github.com/a-novel-kit/golib/httpf"
	"github.com/a-novel-kit/golib/logging"
	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/postgres"
	"github.com/a-novel-kit/golib/servicetoken"
)

// Main holds the top-level application settings.
type Main struct {
	// Name of the application, as it appears in logs and tracing.
	Name string
	// DowntimeStart is when a planned downtime starts; nil when none is planned. From then until
	// it is removed, the service refuses work and leaves its database alone.
	DowntimeStart *time.Time
}

// Dependencies configures how the service reaches the services it calls.
type Dependencies struct {
	// ServiceJSONKeys locates the JSON Keys service, which verifies access tokens, and says how to
	// dial it.
	ServiceJSONKeys grpcf.ClientConfig
}

// Limits bounds what one caller sends, below the REST server's own limits. The server's MaxRequestSize fits
// a batch, so the routes that write one item cap their body lower, and its rate covers a cheap request, so the
// routes that write a document count each caller's writes.
type Limits struct {
	// MaxItemRequestSize caps the body of a route that writes one item, in bytes. It must fit the content of
	// an instance, and its links, so it stays above [Caps.ContentBytes] and [Caps.LinksBytes].
	MaxItemRequestSize int64
	// RateLimitDocumentWrite caps each signed-in user's writes of a document, the content of an instance or
	// its links, on top of the router's rate. Each route that writes one counts on a budget of its own. A
	// write past it answers 429.
	RateLimitDocumentWrite httpf.Rate
	// RateLimitPluginVersionWriteBurst and RateLimitPluginVersionWrite cap the versions each API key
	// publishes, within a short window and a long one, on top of the router's rate. Every request the key
	// signed counts, whatever its answer. One past either window answers 429.
	RateLimitPluginVersionWriteBurst httpf.Rate
	RateLimitPluginVersionWrite      httpf.Rate
	// RateLimitPluginMessagesWriteBurst and RateLimitPluginMessagesWrite cap the writes of translations each
	// API key sends, counted as its publications are.
	RateLimitPluginMessagesWriteBurst httpf.Rate
	RateLimitPluginMessagesWrite      httpf.Rate
	// RateLimitPluginProofsWriteBurst and RateLimitPluginProofsWrite cap the requests each API key sends to
	// sign versions again, counted as its publications are.
	RateLimitPluginProofsWriteBurst httpf.Rate
	RateLimitPluginProofsWrite      httpf.Rate
	// RateLimitPluginChecksumsRead caps the pages of checksums each API key reads, on top of the router's
	// rate. One past it answers 429.
	RateLimitPluginChecksumsRead httpf.Rate
}

// Caps bounds the documents a project stores: the content of its instances, and their links.
// The service never reads what a document means, so these are the only rules it holds one to.
type Caps struct {
	// ContentBytes caps the content of an instance, in bytes of JSON as the database stores it: with one space after
	// each comma and each colon and no other whitespace, each character in UTF-8 unless JSON needs its escape, and
	// each number in full, so an exponent adds its digits.
	ContentBytes int
	// DocumentDepth caps how deep a content nests its arrays and objects.
	DocumentDepth int
	// InstancesPerProject caps the instances a project holds. A project past it after the cap is lowered keeps
	// its instances, and refuses new ones until it is back under.
	InstancesPerProject int

	// Links caps how many links an instance stores.
	Links int
	// LinksBytes caps the links of an instance, in bytes of JSON as the database stores it.
	LinksBytes int
	// LinkTargetLength caps the target of either end of a link, in characters.
	LinkTargetLength int
	// LinkRelationshipBytes caps the relationship of a link, in bytes.
	LinkRelationshipBytes int
}

// App is the complete configuration the service reads at startup.
type App struct {
	// App holds the top-level application settings.
	App Main
	// Dependencies configures the services the service calls.
	Dependencies Dependencies
	// Permissions maps each role, and each purpose of API keys, to the permissions it grants.
	Permissions Permissions
	// Rest configures the REST server.
	Rest httpf.ServerConfig
	// ServiceToken names the service tokens the REST server accepts. Without an issuer, the server
	// refuses to start unless its IssuerOptional field lets it take every request.
	ServiceToken servicetoken.Config
	// Limits bounds what one request carries, below the REST server's own limits.
	Limits Limits
	// Caps bounds the documents a project stores.
	Caps Caps

	// Otel configures the OpenTelemetry exporter.
	Otel otel.Config
	// Logger is the application logger the REST handlers report their errors to.
	Logger logging.Log
	// RestLogger configures the REST request logging middleware.
	RestLogger logging.HTTPConfig
	// Postgres configures the PostgreSQL connection.
	Postgres postgres.Config
}
