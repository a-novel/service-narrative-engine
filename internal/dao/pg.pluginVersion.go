package dao

import (
	"encoding/json"
	"time"

	"github.com/uptrace/bun"
)

// PluginVersionKey names one version of a plugin, as the registry's tables key it.
type PluginVersionKey struct {
	// Plugin is the plugin's name, which identifies it across its versions.
	Plugin string `bun:"plugin,pk"`

	Major int `bun:"major,pk"`
	Minor int `bun:"minor,pk"`
	Patch int `bun:"patch,pk"`
	// Prerelease holds the prerelease identifiers of a semantic version, such as dev.1. Empty for a release.
	Prerelease string `bun:"prerelease,pk"`
}

// PluginVersion is one published version of a plugin. The registry never deletes one, and never changes its
// schema, its exports, its rules or its modules.
type PluginVersion struct {
	bun.BaseModel `bun:"table:plugin_versions,alias:plugin_versions"`

	PluginVersionKey

	// Schema is the JSON Schema the content of an instance follows.
	Schema json.RawMessage `bun:"schema,type:jsonb"`
	// Exports holds the lists of linkable items an instance exposes, by name.
	Exports json.RawMessage `bun:"exports,type:jsonb"`
	// Links holds the rules that derive dynamic links from the content of an instance, by relationship: an empty
	// JSON object for a version that declares none.
	Links json.RawMessage `bun:"links,type:jsonb"`
	// Migration is the JavaScript module that brings content from the previous version to this one. Nil when
	// the version needs none.
	Migration []byte `bun:"migration"`
	// UI is the JavaScript module that renders the plugin.
	UI []byte `bun:"ui"`

	// Proof is the token the publisher's API key signed for the version, a compact JWT. Nil for a version
	// published without a key.
	Proof *string `bun:"proof"`
	// APIKeyID is the ID of the API key that signed Proof. Nil when Proof is.
	APIKeyID *string `bun:"api_key_id"`

	// MessagesIssuedAt is the "iat" of the request token that last wrote the translations, the publication
	// included. Nil when no API key signed that write.
	MessagesIssuedAt *time.Time `bun:"messages_issued_at"`

	PublishedAt time.Time `bun:"published_at"`
}

// PluginVersionChecksums names one version of a plugin with what its proof vouches for: the checksums of its
// modules.
type PluginVersionChecksums struct {
	PluginVersionKey

	// UIChecksum is the SHA-256 of the UI module in lowercase hex.
	UIChecksum string `bun:"ui_checksum"`
	// MigrationChecksum is the SHA-256 of the migration module in lowercase hex. Nil when the version ships
	// none.
	MigrationChecksum *string `bun:"migration_checksum"`

	// APIKeyID is the ID of the API key that signed the proof of the version. Nil for a version published
	// without a key.
	APIKeyID *string `bun:"api_key_id"`

	PublishedAt time.Time `bun:"published_at"`
}
