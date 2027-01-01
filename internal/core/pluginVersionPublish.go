package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// PluginVersionPublishDao stores one version of a plugin with its translations.
type PluginVersionPublishDao interface {
	Exec(ctx context.Context, request *dao.PluginVersionInsertRequest) error
}

// PluginVersionPublishRequest holds one whole version of a plugin.
type PluginVersionPublishRequest struct {
	// Plugin is the plugin's name, a DNS label (RFC 1035).
	Plugin string `validate:"required,dns_rfc1035_label"`
	// Version is the version to publish, as a semantic version without build metadata. A prerelease, such as
	// 1.2.0-dev.1, publishes as a release does.
	Version string `validate:"required,pluginversion"`

	// Schema is the JSON Schema the content of an instance follows, of 256 KiB at most. A "$ref" names the
	// schema or one of its subschemas, by its JSON Pointer or its "$anchor", in the characters a URI fragment
	// holds without percent-encoding: A-Z a-z 0-9 . _ ~ ! $ & ' ( ) * + , ; = : @ / ? and -. No two subschemas
	// share an "$anchor". No subschema uses "$dynamicRef", "$dynamicAnchor", "$recursiveRef",
	// "$recursiveAnchor" or "format", and none below the root has an "$id" or an "id". Each keyword that holds
	// subschemas holds them in the shape draft 2020-12 gives it, as "items" holds one and "allOf" a list of
	// one at least, and none is "additionalItems", "definitions" or "dependencies", which that draft dropped.
	// Beside the keywords that hold subschemas, only "default", "const" and "dependentRequired" may have a
	// JSON object as their value: any other keyword with one, as a custom annotation, is refused. Each keyword
	// of [pluginSchemaValues] holds a value of its type, as "required" holds a list of names, and "$schema",
	// at the root alone, names draft 2020-12. A "pattern" is not compiled.
	Schema json.RawMessage `validate:"required,maxbytes=262144,pluginschema"`
	// Exports holds the lists of linkable items an instance exposes, by name, in 256 KiB at most.
	Exports json.RawMessage `validate:"required,maxbytes=262144,pluginexports"`
	// Links holds the rules that derive dynamic links from the content of an instance, by relationship, in 256
	// KiB at most. Nil when the version declares none.
	Links json.RawMessage
	// UI is the JavaScript module that renders the plugin, of 1 MiB at most.
	UI []byte `validate:"required,min=1,max=1048576"`
	// Migration is the JavaScript module that brings content from the previous version to this one, of 256 KiB
	// at most. Nil when the version needs none.
	Migration []byte `validate:"omitempty,min=1,max=262144"`

	// Languages holds the translations of the version by language, a BCP 47 tag in its canonical spelling, as
	// "fr-FR" is: [PluginLanguageEnglish], and 99 other languages at most.
	Languages map[string]PluginTranslation `validate:"required,pluginenglish,max=100,dive"`

	// Proof is the token the API key of the request signed for the version: a compact JWT of type "proof+jwt",
	// of 4096 characters at most. Its claims name the plugin and the version, and carry the SHA-256 of each
	// module in lowercase hex. Empty when no key authenticated the request.
	Proof string `validate:"omitempty,max=4096"`
	// APIKeyID is the ID of the API key that authenticated the request. Empty for a request the route took
	// without a key, as a local stack does. The route sets it, never the caller.
	APIKeyID string
	// IssuedAt is the "iat" of the request token, in whole seconds, which the version keeps as the last write
	// of its translations: [PluginMessagesUpdate] refuses a write signed no later. Zero for a request the route
	// took without a token. The route sets it, never the caller.
	IssuedAt time.Time
}

// PluginVersionPublish adds one version of a plugin to the registry, whole: its manifest, its modules and its
// translations, or nothing. The schema, the exports, the rules and the modules of a version never change once
// published, so publishing one the registry holds returns [ErrPluginVersionExists] and leaves it as it is. Its
// translations may be replaced, and its proof signed again.
//
// The route verifies its caller, an API key. The version carries a proof that key signed, which the registry
// stores with the ID of the key once it vouches for the version, and refuses with a [FieldError] at proof
// otherwise. A version published without a key stores neither.
type PluginVersionPublish struct {
	dao      PluginVersionPublishDao
	jsonKeys PluginProofServiceJSONKeys
}

func NewPluginVersionPublish(dao PluginVersionPublishDao, jsonKeys PluginProofServiceJSONKeys) *PluginVersionPublish {
	return &PluginVersionPublish{dao: dao, jsonKeys: jsonKeys}
}

func (service *PluginVersionPublish) Exec(ctx context.Context, request *PluginVersionPublishRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginVersionPublish")
	defer span.End()

	span.SetAttributes(
		attribute.String("plugin.name", request.Plugin),
		attribute.String("plugin.version", request.Version),
	)

	err := checkPluginLanguages(request.Languages)
	if err != nil {
		return otel.ReportError(span, err)
	}

	err = validate.Struct(request)
	if err != nil {
		return otel.ReportError(span, errors.Join(err, ErrInvalidRequest))
	}

	err = checkPluginDocuments(request)
	if err != nil {
		return otel.ReportError(span, err)
	}

	key, err := parsePluginVersion(request.Version)
	if err != nil {
		return otel.ReportError(span, err)
	}

	key.Plugin = request.Plugin

	err = service.checkProof(ctx, request)
	if err != nil {
		return otel.ReportError(span, err)
	}

	links := request.Links
	if links == nil {
		links = json.RawMessage(`{}`)
	}

	err = service.dao.Exec(ctx, &dao.PluginVersionInsertRequest{
		PluginVersionKey: key,
		Schema:           request.Schema,
		Exports:          request.Exports,
		Links:            links,
		Migration:        request.Migration,
		UI:               request.UI,
		Proof:            lo.EmptyableToPtr(request.Proof),
		APIKeyID:         lo.EmptyableToPtr(request.APIKeyID),
		Languages:        sortPluginTranslations(request.Languages),
		IssuedAt:         lo.EmptyableToPtr(request.IssuedAt),
		// The registry keeps whole seconds, and PostgreSQL rounds what it is given. A whole second already
		// past keeps the publication, and the Last-Modified of its modules, from standing ahead of the
		// clock (RFC 9110, section 8.8.2.1).
		Now: time.Now().Truncate(time.Second),
	})
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("insert version: %w", err))
	}

	return nil
}

// checkPluginDocuments returns a [FieldError] unless the database stores each JSON document of a version as it
// is, within [pluginDocumentBytes]: its schema, its exports, its rules and the messages of each language. It also
// checks the shape of the rules, which no tag does. A version caps no depth of its own: the standard library reads
// no document past its own limit.
func checkPluginDocuments(request *PluginVersionPublishRequest) error {
	err := checkDocument("schema", request.Schema, pluginDocumentBytes, math.MaxInt)
	if err != nil {
		return err
	}

	err = checkDocument("exports", request.Exports, pluginDocumentBytes, math.MaxInt)
	if err != nil {
		return err
	}

	if request.Links != nil {
		err = checkPluginLinks(request.Links, request.Exports)
		if err != nil {
			return err
		}
	}

	return checkPluginTranslations(request.Languages)
}

// checkPluginLinks returns a [FieldError] at the first place where the rules of a version break: the document that
// holds them, an object of rules by relationship, or a rule out of [pluginRuleShape]. A relationship is any text.
// The registry reads no content, so whether a rule finds its steps in one is the host's to check.
func checkPluginLinks(links, exports json.RawMessage) error {
	err := checkDocument("links", links, pluginDocumentBytes, math.MaxInt)
	if err != nil {
		return err
	}

	var rules map[string]any

	// A number too large for a float64 breaks the shape at its own place, as any other number does.
	decoder := json.NewDecoder(bytes.NewReader(links))
	decoder.UseNumber()

	err = decoder.Decode(&rules)
	if err != nil || rules == nil {
		return &FieldError{Path: "links", Rule: rulePluginLinks}
	}

	// Go randomizes the order of a map, and the first refused rule is the one reported.
	for _, relationship := range slices.Sorted(maps.Keys(rules)) {
		if place, broken := pluginRuleShape.broken(rules[relationship]); broken {
			return &FieldError{Path: "links" + pathKey(relationship) + place, Rule: rulePluginLinks}
		}
	}

	return checkPluginLinkTargets(rules, exports)
}

// checkPluginLinkTargets returns a [FieldError] at the first rule whose steps are addressed under the name of an
// export and select other items than it. One address then means one item, whichever way a host reads it. It takes
// rules and exports that already have their shape.
func checkPluginLinkTargets(rules map[string]any, exports json.RawMessage) error {
	// A document may repeat a member, and its last value counts. A struct would read each value, and refuse a first
	// one of another type.
	var exported map[string]any

	err := json.Unmarshal(exports, &exported)
	if err != nil {
		return fmt.Errorf("decode the exports: %w", err)
	}

	for _, relationship := range slices.Sorted(maps.Keys(rules)) {
		rule, _ := rules[relationship].(map[string]any)
		steps, _ := rule["steps"].(map[string]any)
		target, _ := steps["target"].(string)

		export, isExport := exported[target].(map[string]any)
		if !isExport {
			continue
		}

		for _, member := range []string{pluginSelectMember, "id"} {
			if steps[member] != export[member] {
				return &FieldError{Path: "links" + pathKey(relationship) + ".steps." + member, Rule: rulePluginLinks}
			}
		}
	}

	return nil
}

// checkProof returns a [FieldError] at proof unless the proof of a version vouches for it: the API key of the
// request signed it, for this plugin, this version and the modules the registry stores. A request no key
// authenticated carries no proof, and passes.
func (service *PluginVersionPublish) checkProof(ctx context.Context, request *PluginVersionPublishRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginVersionPublish(checkProof)")
	defer span.End()

	if request.APIKeyID == "" && request.Proof == "" {
		return nil
	}

	// A proof no key vouches for is as good as none, and a key publishes nothing it does not sign.
	if request.APIKeyID == "" || request.Proof == "" {
		return otel.ReportError(span, fmt.Errorf(
			"%w: a proof and the api key of the request come together", &FieldError{Path: "proof", Rule: rulePluginProof},
		))
	}

	opts := pluginProofOpts{
		path: "proof", proof: request.Proof, apiKeyID: request.APIKeyID,
		plugin: request.Plugin, version: request.Version,
		uiSHA256: pluginModuleSHA256(request.UI),
	}

	if request.Migration != nil {
		opts.migrationSHA256 = new(pluginModuleSHA256(request.Migration))
	}

	err := checkPluginProof(ctx, service.jsonKeys, opts)
	if err != nil {
		return otel.ReportError(span, err)
	}

	return nil
}

// pluginModuleSHA256 returns the SHA-256 of a module in lowercase hex, as the registry serves its checksum.
func pluginModuleSHA256(module []byte) string {
	sum := sha256.Sum256(module)

	return hex.EncodeToString(sum[:])
}
