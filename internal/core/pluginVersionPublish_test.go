package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/samber/lo"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
	"github.com/a-novel/service-json-keys/v2/pkg/go/servicejsonkeystest"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	coremocks "github.com/a-novel/service-narrative-engine/v2/internal/core/mocks"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// pluginExportsCases holds the documents the exports of a version accept or refuse. The JS client's tests run
// the same file, so both validators agree on every case.
//
//go:embed testdata/plugin.exports.cases.json
var pluginExportsCases []byte

// pluginLinksCases holds the documents the rules of a version accept or refuse, each refused one with its place in
// the body. The JS client's tests run the same file, so both validators agree on every case.
//
//go:embed testdata/plugin.links.cases.json
var pluginLinksCases []byte

// The caps of a published version: 1 MiB for the UI module, 256 KiB for each other document, and 4096
// characters for the proof.
const (
	pluginUIBytesMax       = 1 << 20
	pluginDocumentBytesMax = 256 << 10
	pluginProofMax         = 4096
)

// pluginSchemaOf returns a plugin schema that holds a subschema under each keyword of a JSON Schema that takes
// one, a list of them, or a map of them.
func pluginSchemaOf(subschema string) map[string]string {
	single := []string{
		"additionalProperties", "contains", "contentSchema", "else", "if", "items", "not", "propertyNames", "then",
		"unevaluatedItems", "unevaluatedProperties",
	}
	list := []string{"allOf", "anyOf", "oneOf", "prefixItems"}
	named := []string{"$defs", "dependentSchemas", "patternProperties", "properties"}

	schemas := make(map[string]string, len(single)+len(list)+len(named))

	for _, keyword := range single {
		schemas[keyword] = `{"type": "object", "` + keyword + `": ` + subschema + `}`
	}

	// A list and a map hold a boolean subschema before the one under test.
	for _, keyword := range list {
		schemas[keyword] = `{"type": "object", "` + keyword + `": [true, ` + subschema + `]}`
	}

	for _, keyword := range named {
		schemas[keyword] = `{"type": "object", "` + keyword + `": {"a": false, "b": ` + subschema + `}}`
	}

	return schemas
}

func TestPluginVersionPublish(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	const (
		schema  = `{"type": "object", "default": {"beats": []}, "properties": {"beats": {"type": "array"}}}`
		exports = `{"scenes": {"name": "exports.scenes", "select": "$.beats[*].scenes[*]", "id": "/id", "label": "/title"}}`
		ui      = `export default { mount() {} };`
		migrate = `export default (content) => ({ migrated: content });`

		// The proof a publisher sends with a version, and the ID of the API key that signed both the proof
		// and the request.
		proof    = "header.claims.signature"
		apiKeyID = "publisher-key"

		// A schema whose references each name the schema or one of its subschemas: by a pointer, whose tokens
		// are escaped and hold each character a reference may, by an anchor declared after its use, through a
		// list, to a boolean, and with "#" alone. Only its root has an "$id" and an "id".
		localReferences = `{
			"$id": "https://example.com/scenes.json",
			"id": "scenes.json",
			"$ref": "#/$defs/beat",
			"$defs": {
				"beat": {"$ref": "#beat"},
				"named": {"$anchor": "beat", "items": {"$ref": "#"}},
				"other": {"$anchor": "_B-9.z", "not": {"$ref": "#_B-9.z"}},
				"a/b~c": {"allOf": [true, {"$ref": "#/$defs/a~1b~0c"}]},
				"~1.-_!$&'()*+,;=:@?": {"$ref": "#/$defs/~01.-_!$&'()*+,;=:@?"},
				"listed": {"anyOf": [{"$ref": "#/$defs/a~1b~0c/allOf/0"}, {"$ref": "#/$defs/listed/anyOf/1"}]}
			}
		}`
		// A schema that holds keywords as data: a property named after one is no keyword, and neither is the
		// content of a default, of an enum or of a const. The anchor of the root is the only one.
		keywordsAsData = `{
			"$anchor": "node",
			"properties": {
				"format": {"type": "string"}, "$ref": {"type": "string"}, "$dynamicRef": true,
				"id": {"type": "string"}, "$anchor": {"type": "string"}, "definitions": true
			},
			"default": {
				"format": "date", "$ref": "https://example.com/schema.json", "$id": "https://example.com",
				"id": 1, "$anchor": "no anchor", "dependencies": {"a": {}}, "allOf": {}, "not": [{}],
				"x-note": {"$anchor": "node"}
			},
			"enum": [{"$dynamicAnchor": "node"}],
			"examples": [{"$anchor": "node", "id": "#node", "$recursiveRef": "#"}],
			"const": {"$dynamicRef": "#node", "$anchor": "node"},
			"required": ["format"]
		}`
		// A schema that holds each keyword in the shape draft 2020-12 gives it, with a boolean subschema in each
		// shape.
		keywordShapes = `{
			"additionalProperties": false, "contains": {}, "contentSchema": {}, "if": {}, "then": true, "else": {},
			"items": {}, "not": {}, "propertyNames": {}, "unevaluatedItems": {}, "unevaluatedProperties": {},
			"allOf": [true], "anyOf": [{}], "oneOf": [{}, false], "prefixItems": [{}],
			"$defs": {}, "dependentSchemas": {"a": true}, "patternProperties": {"^a": {}}, "properties": {"a": {}},
			"dependentRequired": {"a": ["b"]}, "const": {"a": 1}
		}`
		// A schema that holds each keyword of a known type with a value of that type: each name of a type, a
		// count written 1.0, an empty enum, a required name no property declares, and patterns the server
		// does not compile, the first of which no host does. Its other keywords are annotations.
		keywordValues = `{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"$comment": "A note.", "title": "Scenes", "description": "The scenes of a story.",
			"type": ["object", "null"], "required": ["a", "missing"], "maxProperties": 10, "minProperties": 0,
			"dependentRequired": {"a": ["b", "c"], "b": []},
			"properties": {
				"a": {
					"type": "string", "pattern": "(", "maxLength": 1.0, "minLength": 0,
					"contentEncoding": "base64", "contentMediaType": "text/plain",
					"deprecated": false, "readOnly": true, "writeOnly": false,
					"enum": [], "examples": [1, {"type": 5}], "const": 5, "default": null
				},
				"b": {
					"type": "number", "multipleOf": 0.5,
					"maximum": 1e3, "exclusiveMaximum": 2, "minimum": -1.5, "exclusiveMinimum": -2
				},
				"c": {
					"type": "array", "maxItems": 3, "minItems": 1, "uniqueItems": true,
					"contains": {"pattern": "(?<=a)b"}, "maxContains": 2, "minContains": 1
				},
				"d": {"type": "integer"}, "e": {"type": "boolean"}
			},
			"patternProperties": {"(": {}},
			"x-order": 5, "x-tags": ["a", {"type": 5}], "x-none": null, "x-type": "strin"
		}`
	)

	english := core.PluginTranslation{
		Title: "Scenes Composer", Description: "Lays a story out in beats and scenes.",
		Messages: json.RawMessage(`{"exports": {"scenes": "Scenes"}}`),
	}
	french := core.PluginTranslation{
		Title: "Compositeur de scènes", Description: "Découpe une histoire en temps forts et en scènes.",
		Messages: json.RawMessage(`{"exports": {"scenes": "Scènes"}}`),
	}

	// valid returns a request the registry takes, changed by each of changes.
	valid := func(changes ...func(request *core.PluginVersionPublishRequest)) *core.PluginVersionPublishRequest {
		request := &core.PluginVersionPublishRequest{
			Plugin: "scenes-composer", Version: "1.10.0",
			Schema: json.RawMessage(schema), Exports: json.RawMessage(exports),
			UI: []byte(ui), Migration: []byte(migrate),
			Languages: map[string]core.PluginTranslation{"fr": french, "en": english},
		}

		for _, change := range changes {
			change(request)
		}

		return request
	}

	// signedAt is the iat of the request token of a signed request.
	signedAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// signed gives a request the proof of its version, and the API key that authenticated it with a token
	// signed at signedAt.
	signed := func(request *core.PluginVersionPublishRequest) {
		request.Proof, request.APIKeyID, request.IssuedAt = proof, apiKeyID, signedAt
	}

	noMigration := func(request *core.PluginVersionPublishRequest) { request.Migration = nil }

	// digest returns the SHA-256 of a module in lowercase hex, as a proof carries it.
	digest := func(module string) string {
		sum := sha256.Sum256([]byte(module))

		return hex.EncodeToString(sum[:])
	}

	// proofClaims returns the claims the proof of a valid request adds to the registered ones, changed by each
	// of changes.
	proofClaims := func(changes ...func(claims map[string]any)) map[string]any {
		claims := map[string]any{
			"plugin": "scenes-composer", "version": "1.10.0",
			"uiSHA256": digest(ui), "migrationSHA256": digest(migrate),
		}

		for _, change := range changes {
			change(claims)
		}

		return claims
	}

	withClaim := func(claim string, value any) func(claims map[string]any) {
		return func(claims map[string]any) { claims[claim] = value }
	}

	noMigrationClaim := func(claims map[string]any) { delete(claims, "migrationSHA256") }

	daoLanguage := func(language string, translations core.PluginTranslation) dao.PluginVersionInsertLanguage {
		return dao.PluginVersionInsertLanguage{
			Language: language, Title: translations.Title, Description: translations.Description,
			Messages: translations.Messages,
		}
	}

	// stored returns the write a valid request asks for, changed by each of changes. English comes first: the
	// languages are stored in the order of their tags.
	stored := func(changes ...func(request *dao.PluginVersionInsertRequest)) *dao.PluginVersionInsertRequest {
		request := &dao.PluginVersionInsertRequest{
			Plugin: "scenes-composer", Major: 1, Minor: 10,
			Schema: json.RawMessage(schema), Exports: json.RawMessage(exports), Links: json.RawMessage(`{}`),
			UI: []byte(ui), Migration: []byte(migrate),
			Languages: []dao.PluginVersionInsertLanguage{daoLanguage("en", english), daoLanguage("fr", french)},
		}

		for _, change := range changes {
			change(request)
		}

		return request
	}

	// stores gives a write the proof of a signed request, the ID of its key, and the iat of its token, which the
	// version keeps as the last write of its translations.
	stores := func(request *dao.PluginVersionInsertRequest) {
		request.Proof, request.APIKeyID, request.IssuedAt = new(proof), new(apiKeyID), new(signedAt)
	}

	// jsonKeysMock is what JSON Keys answers to the proof of a request.
	type jsonKeysMock struct {
		// keyID is the ID of the API key that signed the proof.
		keyID string
		// claims are the claims JSON Keys decodes from the proof.
		claims map[string]any

		err error
	}

	type testCase struct {
		name string

		request *core.PluginVersionPublishRequest

		// jsonKeysMock is the answer of JSON Keys, which verifies the proof of the request. It is not called
		// when the mock is nil.
		jsonKeysMock *jsonKeysMock

		// daoRequest is the write the service asks for, whose instant the service captures. The DAO is not
		// called when it is nil, so nothing is stored.
		daoRequest *dao.PluginVersionInsertRequest
		daoErr     error

		expectErr error
		// expectFault marks an error the request did not cause, which never reads as an invalid request.
		expectFault bool
		// expectField is the field a refused request breaks, as the validator names it under the request, and
		// expectRule the rule it breaks.
		expectField string
		expectRule  string
		// expectRefused is the field a check past the validator refuses, by its path in the body, and the rule
		// it breaks: a document the database would not store as it is, or a proof that does not vouch for the
		// version.
		expectRefused *core.FieldError
	}

	// refusedProof returns a case for a signed request, changed by each of changes, whose proof does not vouch
	// for its version: the refusal names the proof. Nothing is stored.
	refusedProof := func(name string, answer *jsonKeysMock, changes ...func(*core.PluginVersionPublishRequest)) testCase {
		changes = append([]func(*core.PluginVersionPublishRequest){signed}, changes...)

		return testCase{
			name: "Error/Proof/" + name, request: valid(changes...),
			jsonKeysMock: answer,
			expectErr:    core.ErrInvalidRequest, expectRefused: &core.FieldError{Path: "proof", Rule: "pluginproof"},
		}
	}

	// invalid returns a case for a request a check refuses, naming the field and the rule it breaks.
	invalid := func(name, field, rule string, change func(request *core.PluginVersionPublishRequest)) testCase {
		return testCase{
			name: "Error/" + name, request: valid(change),
			expectErr: core.ErrInvalidRequest, expectField: field, expectRule: rule,
		}
	}

	// unstorable returns a case for a request that holds what the registry does not store, as a document the
	// database would change, naming it by its path in the body and the rule it breaks.
	unstorable := func(name, path, rule string, change func(request *core.PluginVersionPublishRequest)) testCase {
		return testCase{
			name: "Error/" + name, request: valid(change),
			expectErr: core.ErrInvalidRequest, expectRefused: &core.FieldError{Path: path, Rule: rule},
		}
	}

	withSchema := func(schema string) func(request *core.PluginVersionPublishRequest) {
		return func(request *core.PluginVersionPublishRequest) { request.Schema = json.RawMessage(schema) }
	}

	withExports := func(exports string) func(request *core.PluginVersionPublishRequest) {
		return func(request *core.PluginVersionPublishRequest) { request.Exports = json.RawMessage(exports) }
	}

	withLinks := func(links string) func(request *core.PluginVersionPublishRequest) {
		return func(request *core.PluginVersionPublishRequest) { request.Links = json.RawMessage(links) }
	}

	// sceneLinks returns a rule that addresses its steps under target.
	sceneLinks := func(selector, id, target string) string {
		return `{"order": {"rule": "sequence", "steps": {"select": "` + selector + `", "id": "` + id +
			`", "target": "` + target + `"}}}`
	}

	// Two rules, whose members have the same names.
	const twoRules = `{
		"order": {"rule": "sequence", "steps": {"select": "$.beats[*]", "id": "/id", "target": "beats"}},
		"echo": {"rule": "sequence", "steps": {"select": "$.beats[*]", "id": "/id", "target": "beats"}}
	}`

	// storedLinks returns one rule the database stores in size bytes, sent without a space: the database writes one
	// after each of its 6 colons and 3 commas. Its relationship pads it.
	storedLinks := func(size int) string {
		const spaces, rest = 9, `":{"rule":"sequence","steps":{"select":"$","id":"","target":"a"}}}`

		return `{"` + strings.Repeat("a", size-spaces-len(`{"`+rest)) + rest
	}

	// indented returns a document over several lines, with more whitespace than the database writes.
	indented := func(document string) string {
		var lines bytes.Buffer

		require.NoError(t, json.Indent(&lines, []byte(document), "\t", "\t"))

		return lines.String()
	}

	withEnglish := func(change func(english *core.PluginTranslation)) func(*core.PluginVersionPublishRequest) {
		return func(request *core.PluginVersionPublishRequest) {
			changed := english
			change(&changed)

			request.Languages = map[string]core.PluginTranslation{"en": changed}
		}
	}

	// A document of exactly size bytes: a JSON object whose one member pads it.
	document := func(size int) json.RawMessage {
		return json.RawMessage(`{"pad": "` + strings.Repeat("a", size-len(`{"pad": ""}`)) + `"}`)
	}

	// escaped returns a document the database stores in size bytes, sent with each character of two bytes as an
	// escape of six.
	escaped := func(size int) json.RawMessage {
		pad := size - len(`{"pad": ""}`)

		return json.RawMessage(`{"pad": "` + strings.Repeat(`\u00e9`, pad/2) + strings.Repeat("a", pad%2) + `"}`)
	}

	// A schema whose items nest depth times, around a last subschema.
	nested := func(depth int, last string) string {
		return strings.Repeat(`{"items": `, depth) + last + strings.Repeat(`}`, depth)
	}

	manyLanguages := func(count int) func(request *core.PluginVersionPublishRequest) {
		return func(request *core.PluginVersionPublishRequest) {
			request.Languages = map[string]core.PluginTranslation{"en": english}

			// A private use tag per language: x-a0, x-a1, and so on.
			for i := range count - 1 {
				request.Languages["x-a"+strconv.Itoa(i)] = english
			}
		}
	}

	testCases := []testCase{
		{
			name: "Success",

			request: valid(),

			daoRequest: stored(),
		},
		{
			name: "Success/NoMigration",

			request: valid(noMigration),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) { request.Migration = nil }),
		},
		{
			// The proof is stored with the ID of the key that signed it.
			name: "Success/Proof",

			request: valid(signed),

			jsonKeysMock: &jsonKeysMock{keyID: apiKeyID, claims: proofClaims()},

			daoRequest: stored(stores),
		},
		{
			// The proof of a version without a migration carries no digest of one.
			name: "Success/Proof/NoMigration",

			request: valid(signed, noMigration),

			jsonKeysMock: &jsonKeysMock{keyID: apiKeyID, claims: proofClaims(noMigrationClaim)},

			daoRequest: stored(stores, func(request *dao.PluginVersionInsertRequest) { request.Migration = nil }),
		},
		{
			name: "Success/Proof/Longest",

			request: valid(signed, func(request *core.PluginVersionPublishRequest) {
				request.Proof = strings.Repeat("a", pluginProofMax)
			}),

			jsonKeysMock: &jsonKeysMock{keyID: apiKeyID, claims: proofClaims()},

			daoRequest: stored(stores, func(request *dao.PluginVersionInsertRequest) {
				request.Proof = new(strings.Repeat("a", pluginProofMax))
			}),
		},
		{
			// A prerelease publishes as a release does.
			name: "Success/Prerelease",

			request: valid(func(request *core.PluginVersionPublishRequest) { request.Version = "2.0.0-dev.1" }),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.PluginVersionKey = dao.PluginVersionKey{Plugin: "scenes-composer", Major: 2, Prerelease: "dev.1"}
			}),
		},
		{
			name: "Success/EnglishAlone",

			request: valid(withEnglish(func(*core.PluginTranslation) {})),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Languages = []dao.PluginVersionInsertLanguage{daoLanguage("en", english)}
			}),
		},
		{
			name: "Success/NoExport",

			request: valid(func(request *core.PluginVersionPublishRequest) { request.Exports = json.RawMessage(`{}`) }),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) { request.Exports = json.RawMessage(`{}`) }),
		},
		{
			name: "Success/Links",

			request: valid(withLinks(sceneLinks("$.beats[*].scenes[*]", "/id", "scenes"))),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Links = json.RawMessage(sceneLinks("$.beats[*].scenes[*]", "/id", "scenes"))
			}),
		},
		{
			// Steps under a name no export has select what they want.
			name: "Success/Links/TargetNoExport",

			request: valid(withLinks(sceneLinks("$.beats[*]", "/key", "beats"))),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Links = json.RawMessage(sceneLinks("$.beats[*]", "/key", "beats"))
			}),
		},
		{
			name: "Success/Links/Largest",

			request: valid(withLinks(storedLinks(pluginDocumentBytesMax))),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Links = json.RawMessage(storedLinks(pluginDocumentBytesMax))
			}),
		},
		{
			// The whitespace a publisher adds takes no room in the registry, so none of it counts.
			name: "Success/LargestIndented",

			request: valid(
				withLinks(indented(storedLinks(pluginDocumentBytesMax))),
				func(request *core.PluginVersionPublishRequest) {
					request.Schema = json.RawMessage(indented(string(document(pluginDocumentBytesMax))))
				},
			),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Links = json.RawMessage(indented(storedLinks(pluginDocumentBytesMax)))
				request.Schema = json.RawMessage(indented(string(document(pluginDocumentBytesMax))))
			}),
		},
		{
			// Names are unique inside one object, and free from one object to another.
			name: "Success/Links/SameNameInTwoObjects",

			request: valid(withLinks(twoRules)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) { request.Links = json.RawMessage(twoRules) }),
		},
		{
			name: "Success/LargestModules",

			request: valid(func(request *core.PluginVersionPublishRequest) {
				request.UI = bytes.Repeat([]byte("a"), pluginUIBytesMax)
				request.Migration = bytes.Repeat([]byte("a"), pluginDocumentBytesMax)
			}),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.UI = bytes.Repeat([]byte("a"), pluginUIBytesMax)
				request.Migration = bytes.Repeat([]byte("a"), pluginDocumentBytesMax)
			}),
		},
		{
			name: "Success/LargestDocuments",

			request: valid(func(request *core.PluginVersionPublishRequest) {
				request.Schema = document(pluginDocumentBytesMax)
				request.Languages = map[string]core.PluginTranslation{"en": {
					Title:       strings.Repeat("a", pluginDocumentBytesMax),
					Description: strings.Repeat("a", pluginDocumentBytesMax),
					Messages:    document(pluginDocumentBytesMax),
				}}
			}),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = document(pluginDocumentBytesMax)
				request.Languages = []dao.PluginVersionInsertLanguage{{
					Language:    "en",
					Title:       strings.Repeat("a", pluginDocumentBytesMax),
					Description: strings.Repeat("a", pluginDocumentBytesMax),
					Messages:    document(pluginDocumentBytesMax),
				}}
			}),
		},
		{
			// A publisher may escape any character, and the database stores it in UTF-8.
			name: "Success/LargestEscaped",

			request: valid(
				func(request *core.PluginVersionPublishRequest) { request.Schema = escaped(pluginDocumentBytesMax) },
				withEnglish(func(english *core.PluginTranslation) { english.Messages = escaped(pluginDocumentBytesMax) }),
			),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				largest := english
				largest.Messages = escaped(pluginDocumentBytesMax)

				request.Schema = escaped(pluginDocumentBytesMax)
				request.Languages = []dao.PluginVersionInsertLanguage{daoLanguage("en", largest)}
			}),
		},
		{
			name: "Success/MostLanguages",

			request: valid(manyLanguages(100)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Languages = []dao.PluginVersionInsertLanguage{daoLanguage("en", english)}
				for i := range 99 {
					request.Languages = append(request.Languages, daoLanguage("x-a"+strconv.Itoa(i), english))
				}

				// The languages are stored in the order of their tags, which is not the order of their numbers.
				slices.SortFunc(request.Languages, func(a, b dao.PluginVersionInsertLanguage) int {
					return strings.Compare(a.Language, b.Language)
				})
			}),
		},
		{
			name: "Success/Schema/LocalReferences",

			request: valid(withSchema(localReferences)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = json.RawMessage(localReferences)
			}),
		},
		{
			name: "Success/Schema/KeywordsAsData",

			request: valid(withSchema(keywordsAsData)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = json.RawMessage(keywordsAsData)
			}),
		},
		{
			name: "Success/Schema/KeywordShapes",

			request: valid(withSchema(keywordShapes)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = json.RawMessage(keywordShapes)
			}),
		},
		{
			name: "Success/Schema/KeywordValues",

			request: valid(withSchema(keywordValues)),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = json.RawMessage(keywordValues)
			}),
		},
		{
			// Each language is spelled as its tag is in canonical form, and stored in the order of the tags.
			name: "Success/Languages/CanonicalTags",

			request: valid(func(request *core.PluginVersionPublishRequest) {
				request.Languages = map[string]core.PluginTranslation{
					"en": english, "fr-FR": french, "zh-Hant-TW": english, "en-US-u-co-phonebk": english,
				}
			}),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Languages = []dao.PluginVersionInsertLanguage{
					daoLanguage("en", english), daoLanguage("en-US-u-co-phonebk", english),
					daoLanguage("fr-FR", french), daoLanguage("zh-Hant-TW", english),
				}
			}),
		},
		{
			name: "Success/Schema/Deep",

			request: valid(withSchema(nested(5000, `{"type": "string"}`))),

			daoRequest: stored(func(request *dao.PluginVersionInsertRequest) {
				request.Schema = json.RawMessage(nested(5000, `{"type": "string"}`))
			}),
		},
		{
			name: "Error/Exists",

			request: valid(),

			daoRequest: stored(),
			daoErr:     dao.ErrPluginVersionExists,

			expectErr: core.ErrPluginVersionExists,
		},
		{
			name: "Error/Internal",

			request: valid(),

			daoRequest: stored(),
			daoErr:     errFoo,

			expectErr: errFoo,
		},

		refusedProof("OtherKey", &jsonKeysMock{keyID: "other-key", claims: proofClaims()}),
		refusedProof("OtherPlugin", &jsonKeysMock{keyID: apiKeyID, claims: proofClaims(withClaim("plugin", "timeline"))}),
		refusedProof("OtherVersion", &jsonKeysMock{keyID: apiKeyID, claims: proofClaims(withClaim("version", "1.10.1"))}),
		refusedProof("OtherUIDigest", &jsonKeysMock{
			keyID: apiKeyID, claims: proofClaims(withClaim("uiSHA256", digest(migrate))),
		}),
		// A digest is lowercase hex.
		refusedProof("UppercaseUIDigest", &jsonKeysMock{
			keyID: apiKeyID, claims: proofClaims(withClaim("uiSHA256", strings.ToUpper(digest(ui)))),
		}),
		refusedProof("OtherMigrationDigest", &jsonKeysMock{
			keyID: apiKeyID, claims: proofClaims(withClaim("migrationSHA256", digest(ui))),
		}),
		refusedProof("NoMigrationDigest", &jsonKeysMock{keyID: apiKeyID, claims: proofClaims(noMigrationClaim)}),
		refusedProof("MigrationDigestWithoutMigration", &jsonKeysMock{keyID: apiKeyID, claims: proofClaims()}, noMigration),
		refusedProof("EmptyMigrationDigestWithoutMigration", &jsonKeysMock{
			keyID: apiKeyID, claims: proofClaims(withClaim("migrationSHA256", "")),
		}, noMigration),
		// JSON Keys refuses the proof: another kind of token, an unknown or a leaked key, another purpose, a
		// signature that does not verify.
		refusedProof("Refused", &jsonKeysMock{
			err: fmt.Errorf("%w: invalid signature", servicejsonkeys.ErrTokenRejected),
		}),
		// A key publishes nothing it does not sign.
		refusedProof("Missing", nil, func(request *core.PluginVersionPublishRequest) { request.Proof = "" }),
		// Nothing vouches for the key of a proof sent without a request token.
		refusedProof("NoKey", nil, func(request *core.PluginVersionPublishRequest) { request.APIKeyID = "" }),
		{
			// JSON Keys failing is no fault of the publisher.
			name: "Error/Proof/JSONKeysFailure",

			request: valid(signed),

			jsonKeysMock: &jsonKeysMock{err: errFoo},

			expectErr:   errFoo,
			expectFault: true,
		},

		// The name and the version follow the rules of the registry's reads, which their own tests cover.
		invalid("Plugin", "Plugin", "dns_rfc1035_label", func(request *core.PluginVersionPublishRequest) {
			request.Plugin = "Scenes_Composer"
		}),
		invalid("Plugin/Missing", "Plugin", "required", func(request *core.PluginVersionPublishRequest) {
			request.Plugin = ""
		}),
		invalid("Version", "Version", "pluginversion", func(request *core.PluginVersionPublishRequest) {
			request.Version = "1.10.0+build.5"
		}),
		invalid("Version/Missing", "Version", "required", func(request *core.PluginVersionPublishRequest) {
			request.Version = ""
		}),

		invalid("Schema/Missing", "Schema", "required", func(request *core.PluginVersionPublishRequest) {
			request.Schema = nil
		}),
		invalid("Schema/TooLarge", "Schema", "maxbytes", func(request *core.PluginVersionPublishRequest) {
			request.Schema = document(pluginDocumentBytesMax + 1)
		}),
		unstorable("Schema/Null", "schema", "pluginschema", withSchema(`null`)),
		unstorable("Schema/Boolean", "schema", "pluginschema", withSchema(`true`)),
		unstorable("Schema/Array", "schema", "pluginschema", withSchema(`[{"type": "object"}]`)),
		unstorable("Schema/RemoteReference", "schema", "pluginschema", withSchema(
			`{"$ref": "https://example.com/schema.json"}`,
		)),
		unstorable("Schema/RelativeReference", "schema", "pluginschema", withSchema(`{"$ref": "beat.json#/$defs/beat"}`)),
		unstorable("Schema/EmptyReference", "schema", "pluginschema", withSchema(`{"$ref": ""}`)),
		unstorable("Schema/ReferenceNotString", "schema", "pluginschema", withSchema(`{"$ref": {"$defs": {}}}`)),
		unstorable("Schema/DynamicReference", "schema", "pluginschema", withSchema(`{"$dynamicRef": "#node"}`)),
		unstorable("Schema/DynamicAnchor", "schema", "pluginschema", withSchema(`{"$dynamicAnchor": "node"}`)),
		unstorable("Schema/RecursiveReference", "schema", "pluginschema", withSchema(
			`{"type": "object", "properties": {"x": {"$recursiveRef": "#"}}}`,
		)),
		unstorable("Schema/RecursiveAnchor", "schema", "pluginschema", withSchema(`{"$recursiveAnchor": true}`)),
		unstorable("Schema/Format", "schema", "pluginschema", withSchema(`{"type": "string", "format": "date"}`)),
		unstorable("Schema/DeepFormat", "schema", "pluginschema", withSchema(nested(5000, `{"format": "date"}`))),

		invalid("Exports/Missing", "Exports", "required", func(request *core.PluginVersionPublishRequest) {
			request.Exports = nil
		}),
		invalid("Schema/TooLargeEscaped", "Schema", "maxbytes", func(request *core.PluginVersionPublishRequest) {
			request.Schema = escaped(pluginDocumentBytesMax + 1)
		}),
		invalid("English/MessagesTooLargeEscaped", "Languages[en].Messages", "maxbytes", withEnglish(
			func(english *core.PluginTranslation) { english.Messages = escaped(pluginDocumentBytesMax + 1) },
		)),
		invalid("Exports/TooLarge", "Exports", "maxbytes", func(request *core.PluginVersionPublishRequest) {
			request.Exports = document(pluginDocumentBytesMax + 1)
		}),
		// The shared cases of the exports, below, cover each rule of an export.
		unstorable("Exports/PathOutsideSubset", "exports", "pluginexports", withExports(
			`{"scenes": {"name": "exports.scenes", "select": "$..scenes[*]", "id": "/id", "label": "/title"}}`,
		)),
		unstorable("Exports/Null", "exports", "pluginexports", withExports(`null`)),
		unstorable("Exports/NotJSON", "exports", "json", withExports(`{"scenes":`)),

		// Under the name of an export, the steps are the items of that export. The shared cases of the rules, below,
		// cover the shape of a rule.
		unstorable("Links/TargetExportOtherSelect", "links[order].steps.select", "pluginlinks", withLinks(
			sceneLinks("$.beats[*]", "/id", "scenes"),
		)),
		unstorable("Links/TargetExportOtherID", "links[order].steps.id", "pluginlinks", withLinks(
			sceneLinks("$.beats[*].scenes[*]", "/key", "scenes"),
		)),
		unstorable("Links/TooLarge", "links", "maxbytes", withLinks(storedLinks(pluginDocumentBytesMax+1))),
		// A number no float64 holds breaks the shape where it stands, as a smaller one does.
		unstorable("Links/Number", "links[order].rule", "pluginlinks", withLinks(
			`{"order": {"rule": 2, "steps": {"select": "$", "id": "", "target": "a"}}}`,
		)),
		unstorable("Links/NumberPastFloat", "links[order].rule", "pluginlinks", withLinks(
			`{"order": {"rule": 1e400, "steps": {"select": "$", "id": "", "target": "a"}}}`,
		)),
		unstorable("Links/NotJSON", "links", "json", withLinks(`{"order":`)),
		unstorable("Links/Unstorable", "links", "nonul", withLinks(`{"a\u0000b": {}}`)),

		invalid("UI/Missing", "UI", "required", func(request *core.PluginVersionPublishRequest) {
			request.UI = nil
		}),
		invalid("UI/Empty", "UI", "min", func(request *core.PluginVersionPublishRequest) {
			request.UI = []byte{}
		}),
		invalid("UI/TooLarge", "UI", "max", func(request *core.PluginVersionPublishRequest) {
			request.UI = bytes.Repeat([]byte("a"), pluginUIBytesMax+1)
		}),
		invalid("Migration/Empty", "Migration", "min", func(request *core.PluginVersionPublishRequest) {
			request.Migration = []byte{}
		}),
		invalid("Migration/TooLarge", "Migration", "max", func(request *core.PluginVersionPublishRequest) {
			request.Migration = bytes.Repeat([]byte("a"), pluginDocumentBytesMax+1)
		}),

		invalid("Proof/TooLong", "Proof", "max", func(request *core.PluginVersionPublishRequest) {
			signed(request)

			request.Proof = strings.Repeat("a", pluginProofMax+1)
		}),

		invalid("Languages/Missing", "Languages", "required", func(request *core.PluginVersionPublishRequest) {
			request.Languages = nil
		}),
		invalid("Languages/None", "Languages", "pluginenglish", func(request *core.PluginVersionPublishRequest) {
			request.Languages = map[string]core.PluginTranslation{}
		}),
		invalid("Languages/NoEnglish", "Languages", "pluginenglish", func(request *core.PluginVersionPublishRequest) {
			request.Languages = map[string]core.PluginTranslation{"fr": french}
		}),
		// The registry reads English as "en", in that spelling.
		invalid("Languages/EnglishOfARegion", "Languages", "pluginenglish", func(
			request *core.PluginVersionPublishRequest,
		) {
			request.Languages = map[string]core.PluginTranslation{"en-US": english}
		}),
		invalid("Languages/TooMany", "Languages", "max", manyLanguages(101)),
		unstorable("Languages/NotATag", "languages[french!]", "pluginlanguage", func(
			request *core.PluginVersionPublishRequest,
		) {
			request.Languages["french!"] = french
		}),
		invalid("Languages/OtherLanguageWithoutTitle", "Languages[fr].Title", "required", func(
			request *core.PluginVersionPublishRequest,
		) {
			untitled := french
			untitled.Title = ""
			request.Languages["fr"] = untitled
		}),

		invalid("English/NoTitle", "Languages[en].Title", "required", withEnglish(
			func(english *core.PluginTranslation) { english.Title = "" },
		)),
		invalid("English/BlankTitle", "Languages[en].Title", "notblank", withEnglish(
			func(english *core.PluginTranslation) { english.Title = " \t" },
		)),
		invalid("English/TitleTooLong", "Languages[en].Title", "max", withEnglish(
			func(english *core.PluginTranslation) {
				english.Title = strings.Repeat("a", pluginDocumentBytesMax+1)
			},
		)),
		invalid("English/NoDescription", "Languages[en].Description", "required", withEnglish(
			func(english *core.PluginTranslation) { english.Description = "" },
		)),
		invalid("English/BlankDescription", "Languages[en].Description", "notblank", withEnglish(
			func(english *core.PluginTranslation) { english.Description = "\n" },
		)),
		invalid("English/DescriptionTooLong", "Languages[en].Description", "max", withEnglish(
			func(english *core.PluginTranslation) {
				english.Description = strings.Repeat("a", pluginDocumentBytesMax+1)
			},
		)),
		invalid("English/NoMessages", "Languages[en].Messages", "required", withEnglish(
			func(english *core.PluginTranslation) { english.Messages = nil },
		)),
		invalid("English/MessagesTooLarge", "Languages[en].Messages", "maxbytes", withEnglish(
			func(english *core.PluginTranslation) {
				english.Messages = document(pluginDocumentBytesMax + 1)
			},
		)),
		invalid("English/MessagesNull", "Languages[en].Messages", "jsonobject", withEnglish(
			func(english *core.PluginTranslation) { english.Messages = json.RawMessage(`null`) },
		)),
		invalid("English/MessagesArray", "Languages[en].Messages", "jsonobject", withEnglish(
			func(english *core.PluginTranslation) { english.Messages = json.RawMessage(`["Scenes"]`) },
		)),
		invalid("English/TitleNul", "Languages[en].Title", "nonul", withEnglish(
			func(english *core.PluginTranslation) { english.Title = "Scenes\x00Composer" },
		)),
		invalid("English/DescriptionNul", "Languages[en].Description", "nonul", withEnglish(
			func(english *core.PluginTranslation) { english.Description = "Compose\x00scenes" },
		)),

		// InstanceContentUpdate covers each rule of the document check. These prove that every document of a
		// version takes it, under its path in the body.
		unstorable("Schema/Unstorable", "schema", "nonul", withSchema(`{"title": "a\u0000b"}`)),
		unstorable("Exports/Unstorable", "exports", "nolonesurrogate", func(
			request *core.PluginVersionPublishRequest,
		) {
			request.Exports = json.RawMessage(
				`{"scenes": {"name": "\ud83d", "select": "$", "id": "/id", "label": "/title"}}`,
			)
		}),
		// Each repeats a name whose last value is valid, and whose first one is not: at the root, inside another
		// object, and in another spelling.
		unstorable("Schema/RepeatedName", "schema", "uniquenames", withSchema(`{"type": 5, "type": "object"}`)),
		unstorable("Exports/RepeatedNameNested", "exports", "uniquenames", func(
			request *core.PluginVersionPublishRequest,
		) {
			request.Exports = json.RawMessage(
				`{"scenes": {"name": "exports.scenes", "select": 5, "select": "$", "id": "/id", "label": "/title"}}`,
			)
		}),
		unstorable("Links/RepeatedNameNested", "links", "uniquenames", withLinks(
			`{"order": {"rule": "sequence", "steps": {"select": 5, "select": "$", "id": "/id", "target": "beats"}}}`,
		)),
		unstorable("English/MessagesRepeatedNameEscaped", "languages[en].messages", "uniquenames", withEnglish(
			func(english *core.PluginTranslation) {
				english.Messages = json.RawMessage(`{"a": 5, "\u0061": "Scenes"}`)
			},
		)),
		// The same rule answers when the last value is the one that is not valid, and when no value is.
		unstorable("Schema/RepeatedNameLastInvalid", "schema", "uniquenames", withSchema(`{"type": "object", "type": 5}`)),
		unstorable("Exports/RepeatedNameNestedLastInvalid", "exports", "uniquenames", withExports(
			`{"scenes": {"name": "exports.scenes", "select": "$", "select": 5, "id": "/id", "label": "/title"}}`,
		)),
		unstorable("Exports/RepeatedNameInvalid", "exports", "uniquenames", withExports(`{"a": 1, "a": 2}`)),
		unstorable("Links/RepeatedNameNestedLastInvalid", "links", "uniquenames", withLinks(
			`{"order": {"rule": "sequence", "steps": {"select": "$", "select": 5, "id": "/id", "target": "beats"}}}`,
		)),
		// What the database does not store comes before the names and the shape.
		unstorable("Schema/UnstorableInvalid", "schema", "nonul", withSchema(
			`{"title": "a\u0000b", "type": "object", "type": 5}`,
		)),
		unstorable("Exports/UnstorableInvalid", "exports", "nolonesurrogate", withExports(`{"a": "\ud83d", "a": 2}`)),
		// Seventeen numbers of 16001 digits once the database writes them in full, in a document of 150 bytes.
		invalid("Languages/OtherLanguageMessagesStoredTooLarge", "Languages[fr].Messages", "maxbytes", func(
			request *core.PluginVersionPublishRequest,
		) {
			grown := french
			grown.Messages = json.RawMessage(`{"sizes": [` + strings.Repeat("1e16000, ", 16) + `1e16000]}`)
			request.Languages["fr"] = grown
		}),
	}

	// A language has one spelling in the registry, the canonical one of its tag: lowercase "en", a hyphen in
	// "fr-FR", "he" for the deprecated "iw", and "tlh" for the grandfathered "i-klingon".
	for _, language := range []string{"EN", "fr_fr", "iw", "i-klingon"} {
		testCases = append(testCases, unstorable(
			"Languages/OtherSpelling/"+language, "languages["+language+"]", "pluginlanguage",
			func(request *core.PluginVersionPublishRequest) { request.Languages[language] = french },
		))
	}

	// The publisher chooses a relationship, a member the rules do not know and the name of a language. A path writes
	// one as a JSON string when it would read as more of the path, and as it is otherwise.
	for name, written := range map[string]string{
		"order": `order`, "an order": `an order`, "l'été": `l'été`, "a/b": `a/b`, "__proto__": `__proto__`,

		"": `""`, "steps.select": `"steps.select"`, "a[0": `"a[0"`, "a]": `"a]"`, `a"b`: `"a\"b"`, `a\b`: `"a\\b"`,
		"a\nb": `"a\nb"`, "a\x1fb": `"a\u001fb"`, "a\x7fb": "\"a\x7fb\"", "<a.b>": `"<a.b>"`,
	} {
		encoded, err := json.Marshal(name)
		require.NoError(t, err)

		const steps = `"steps": {"select": "$", "id": "", "target": "a"}`

		member := "." + name
		if written != name {
			member = "[" + written + "]"
		}

		testCases = append(
			testCases,
			unstorable("Links/RelationshipNamed/"+written, "links["+written+"].steps.select", "pluginlinks", withLinks(
				strings.Replace(sceneLinks("$..a", "/id", "a"), `"order"`, string(encoded), 1),
			)),
			unstorable("Links/RelationshipOfAnExportNamed/"+written, "links["+written+"].steps.select", "pluginlinks",
				withLinks(strings.Replace(sceneLinks("$.beats[*]", "/id", "scenes"), `"order"`, string(encoded), 1)),
			),
			unstorable("Links/MemberNamed/"+written, "links[order]"+member, "pluginlinks", withLinks(
				`{"order": {"rule": "sequence", `+steps+`, `+string(encoded)+`: 1}}`,
			)),
			unstorable("Languages/Named/"+written, "languages["+written+"]", "pluginlanguage",
				func(request *core.PluginVersionPublishRequest) { request.Languages[name] = french },
			),
		)
	}

	// A reference names the schema or one of its subschemas, and nothing else a host could read as one.
	strayReferences := map[string]string{
		// A host follows the first to a format, cannot resolve the second, and finds no schema at the third.
		// The object under "foo" is refused by itself too.
		"UnknownKeyword": `{"properties": {"x": {"$ref": "#/foo"}}, "foo": {"type": "string", "format": "email"}}`,
		"UnknownKeywordToRemote": `{
			"properties": {"x": {"$ref": "#/foo"}}, "foo": {"$ref": "https://example.com/s.json"}
		}`,
		"Default":        `{"properties": {"x": {"$ref": "#/default"}}, "default": {"type": "string", "format": "email"}}`,
		"KeywordsAsData": strings.Replace(keywordsAsData, `{`, `{"$ref": "#/default",`, 1),

		"NoSubschema":      `{"$ref": "#/$defs/beat", "$defs": {}}`,
		"NamedSubschemas":  `{"$ref": "#/$defs", "$defs": {"beat": {}}}`,
		"ListOfSubschemas": `{"$ref": "#/allOf", "allOf": [{}]}`,
		"UnderBoolean":     `{"$ref": "#/$defs/beat/items", "$defs": {"beat": true}}`,
		"IndexPastTheEnd":  `{"$ref": "#/allOf/1", "allOf": [{}]}`,
		"IndexWithZero":    `{"$ref": "#/allOf/01", "allOf": [{}, {}]}`,
		"IndexWithSign":    `{"$ref": "#/allOf/-0", "allOf": [{}]}`,
		"EscapeUnknown":    `{"$ref": "#/$defs/a~2b", "$defs": {"a~2b": {}}}`,
		"EscapeCutShort":   `{"$ref": "#/$defs/a~", "$defs": {"a~": {}}}`,
		// "~01" spells a tilde then a one, never the slash "~1" stands for.
		"EscapeOrder": `{"$ref": "#/$defs/a~01b", "$defs": {"a/b": {}}}`,

		// A reference holds no percent-encoding: one host reads the first as "a/items", another as "a" then
		// "items". Each reading finds a subschema here, and so does the text as it stands.
		"EncodedSlash": `{
			"$ref": "#/$defs/a%2Fitems", "$defs": {"a": {"items": {}}, "a/items": {}, "a%2Fitems": {}}
		}`,
		"EncodedTilde": `{"$ref": "#/$defs/a%7E0b", "$defs": {"a~b": {}, "a%7E0b": {}}}`,
		// Nor a character a URI fragment holds only once encoded.
		"Space":    `{"$ref": "#/$defs/a b", "$defs": {"a b": {}}}`,
		"Brace":    `{"$ref": "#/$defs/{a}", "$defs": {"{a}": {}}}`,
		"NotASCII": `{"$ref": "#/$defs/scène", "$defs": {"scène": {}}}`,

		"NoAnchor":        `{"$ref": "#beat"}`,
		"AnchorInData":    `{"$ref": "#beat", "default": {"$anchor": "beat"}}`,
		"AnchorAsPointer": `{"$ref": "#/default", "$anchor": "/default", "default": {}}`,
	}

	for name, schema := range strayReferences {
		testCases = append(
			testCases, unstorable("Schema/ReferenceTo/"+name, "schema", "pluginschema", withSchema(schema)),
		)
	}

	// A keyword holds its subschemas in the shape draft 2020-12 gives it. A host throws on the first of these,
	// and refuses every value under the second.
	strayShapes := map[string]string{
		"ObjectForAList": `{"allOf": {}}`,
		"ListForOne":     `{"not": [{}]}`,
		// "items" held a list before draft 2020-12.
		"ItemsAsAList":  `{"items": [{}]}`,
		"TextForOne":    `{"items": "string"}`,
		"NullForOne":    `{"not": null}`,
		"EmptyList":     `{"allOf": []}`,
		"NullForAList":  `{"prefixItems": null}`,
		"ListInAList":   `{"allOf": [[{"type": "string"}]]}`,
		"ListForNames":  `{"properties": []}`,
		"NullForNames":  `{"$defs": null}`,
		"NumberByName":  `{"properties": {"a": 5}}`,
		"ListByName":    `{"$defs": {"beat": [{"type": "string"}]}}`,
		"NumberInAList": `{"anyOf": [{}, 5]}`,
	}

	for name, schema := range strayShapes {
		testCases = append(testCases, unstorable("Schema/Shape/"+name, "schema", "pluginschema", withSchema(schema)))
	}

	// A host reads as a subschema an object under a keyword this check does not read. In the first three, it
	// follows "#beat" to the number, whose anchor or identifier takes the place of the one declared before it.
	strayObjects := map[string]string{
		"AnchorTwin": `{
			"$defs": {"a": {"$anchor": "beat", "type": "string"}}, "properties": {"x": {"$ref": "#beat"}},
			"x-note": {"$anchor": "beat", "type": "number"}
		}`,
		"IDWithAFragment": `{
			"$defs": {"a": {"$anchor": "beat", "type": "string"}}, "properties": {"x": {"$ref": "#beat"}},
			"x-note": {"$id": "#beat", "type": "number"}
		}`,
		"OlderIDWithAFragment": `{
			"$defs": {"a": {"$anchor": "beat", "type": "string"}}, "properties": {"x": {"$ref": "#beat"}},
			"x-note": {"id": "#beat", "type": "number"}
		}`,
		"Annotation": `{"items": {"x-ui": {"widget": "list"}}}`,
		"Enum":       `{"enum": {}}`,
		"Required":   `{"required": {}}`,
		"Examples":   `{"examples": {}}`,
	}

	for name, schema := range strayObjects {
		testCases = append(testCases, unstorable("Schema/Object/"+name, "schema", "pluginschema", withSchema(schema)))
	}

	// Each keyword of a known type refuses a value of another type.
	mistyped := map[string]string{
		"type": `5`, "enum": `5`, "examples": `5`, "multipleOf": `"2"`,
		"maximum": `"1"`, "exclusiveMaximum": `"1"`, "minimum": `"1"`, "exclusiveMinimum": `"1"`,
		"maxLength": `"x"`, "minLength": `"x"`, "maxItems": `"x"`, "minItems": `"x"`,
		"maxContains": `"x"`, "minContains": `"x"`, "maxProperties": `"x"`, "minProperties": `"x"`,
		"uniqueItems": `"yes"`, "deprecated": `"yes"`, "readOnly": `"yes"`, "writeOnly": `"yes"`,
		"required": `"a"`, "dependentRequired": `5`,
		"pattern": `5`, "title": `5`, "description": `5`, "$comment": `5`,
		"contentEncoding": `5`, "contentMediaType": `5`,
	}

	for keyword, value := range mistyped {
		testCases = append(testCases, unstorable(
			"Schema/ValueOf/"+keyword, "schema", "pluginschema",
			withSchema(`{"properties": {"a": {"`+keyword+`": `+value+`}}}`),
		))
	}

	// Nor a value of its type that the keyword does not take. Only the root declares a dialect, and only
	// draft 2020-12.
	strayValues := map[string]string{
		"TypeUnknown":           `{"type": "strin"}`,
		"TypeNull":              `{"type": null}`,
		"TypeEmptyList":         `{"type": []}`,
		"TypeListWithNumber":    `{"type": ["string", 5]}`,
		"TypeListWithUnknown":   `{"type": ["string", "strin"]}`,
		"TypeTwice":             `{"type": ["string", "string"]}`,
		"EnumNull":              `{"enum": null}`,
		"MultipleOfZero":        `{"multipleOf": 0}`,
		"MultipleOfNegative":    `{"multipleOf": -2}`,
		"CountNegative":         `{"minItems": -1}`,
		"CountFraction":         `{"maxLength": 1.5}`,
		"RequiredNumbers":       `{"required": [1]}`,
		"RequiredTwice":         `{"required": ["a", "a"]}`,
		"RequiredNull":          `{"required": null}`,
		"DependentRequiredText": `{"dependentRequired": {"a": "b"}}`,
		"SchemaNumber":          `{"$schema": 5}`,
		"SchemaOtherDialect":    `{"$schema": "http://json-schema.org/draft-07/schema#"}`,
		"SchemaBelowTheRoot":    `{"items": {"$schema": "https://json-schema.org/draft/2020-12/schema"}}`,
	}

	for name, schema := range strayValues {
		testCases = append(testCases, unstorable("Schema/Value/"+name, "schema", "pluginschema", withSchema(schema)))
	}

	// Draft 2020-12 dropped three keywords that held subschemas, and a host may still apply them. Each is
	// refused whatever it holds: an object is refused under them as under any keyword that is not read, so
	// the cases hold another value.
	legacyKeywords := map[string]string{
		"additionalItems": `{"prefixItems": [{}], "additionalItems": false}`,
		"definitions":     `{"definitions": []}`,
		"dependencies":    `{"items": {"dependencies": []}}`,
	}

	for keyword, schema := range legacyKeywords {
		testCases = append(testCases, unstorable("Schema/Legacy/"+keyword, "schema", "pluginschema", withSchema(schema)))
	}

	// An anchor follows its grammar, and names one subschema.
	strayAnchors := map[string]string{
		"Empty":        `{"$anchor": ""}`,
		"LeadingDigit": `{"$anchor": "1beat"}`,
		"NotAString":   `{"$anchor": 1}`,
		// A host decodes the second anchor into the first, and follows "#aA" to the number.
		"Encoded": `{
			"$defs": {"a": {"$anchor": "aA", "type": "string"}, "b": {"$anchor": "a%41", "type": "number"}}
		}`,
		"Repeated": `{"$defs": {"a": {"$anchor": "beat"}, "b": {"items": {"$anchor": "beat"}}}}`,
	}

	for name, schema := range strayAnchors {
		testCases = append(testCases, unstorable("Schema/Anchor/"+name, "schema", "pluginschema", withSchema(schema)))
	}

	// Below the root, an identifier moves the base a reference resolves against.
	for keyword, schema := range pluginSchemaOf(`{"$id": "https://example.com/beat.json"}`) {
		testCases = append(testCases, unstorable("Schema/IDUnder/"+keyword, "schema", "pluginschema", withSchema(schema)))
	}

	// A host reads "id" as it reads "$id", whatever it holds: there, the reference of the last resolves no more.
	olderIDs := map[string]string{
		"Text":       `{"items": {"id": "beat.json"}}`,
		"NotAString": `{"items": {"id": 1}}`,
		"BesideAReference": `{
			"properties": {"x": {"id": "other", "$ref": "#/$defs/name"}}, "$defs": {"name": {"type": "string"}}
		}`,
	}

	for name, schema := range olderIDs {
		testCases = append(testCases, unstorable("Schema/OlderID/"+name, "schema", "pluginschema", withSchema(schema)))
	}

	// A keyword the dialect lacks is refused under every keyword that holds a subschema.
	for keyword, schema := range pluginSchemaOf(`{"format": "date"}`) {
		testCases = append(testCases, unstorable("Schema/FormatUnder/"+keyword, "schema", "pluginschema", withSchema(schema)))
	}

	for keyword, schema := range pluginSchemaOf(`{"$ref": "https://example.com/schema.json"}`) {
		testCases = append(
			testCases, unstorable("Schema/RemoteReferenceUnder/"+keyword, "schema", "pluginschema", withSchema(schema)),
		)
	}

	// The shared cases of the exports run under the names their file gives them.
	var exportsCases []struct {
		Name     string          `json:"name"`
		Valid    bool            `json:"valid"`
		Document json.RawMessage `json:"document"`
	}

	require.NoError(t, json.Unmarshal(pluginExportsCases, &exportsCases))
	require.NotEmpty(t, exportsCases)

	for _, exportsCase := range exportsCases {
		shared := testCase{
			name: "Exports/" + exportsCase.Name,
			request: valid(func(request *core.PluginVersionPublishRequest) {
				request.Exports = exportsCase.Document
			}),
		}

		if exportsCase.Valid {
			shared.daoRequest = stored(func(request *dao.PluginVersionInsertRequest) {
				request.Exports = exportsCase.Document
			})
		} else {
			shared.expectErr = core.ErrInvalidRequest
			shared.expectRefused = &core.FieldError{Path: "exports", Rule: "pluginexports"}
		}

		testCases = append(testCases, shared)
	}

	// The shared cases of the rules do too. Their version has no export, so no step takes the name of one.
	var linksCases []struct {
		Name     string          `json:"name"`
		Refused  string          `json:"refused"`
		Document json.RawMessage `json:"document"`
	}

	require.NoError(t, json.Unmarshal(pluginLinksCases, &linksCases))
	require.NotEmpty(t, linksCases)

	for _, linksCase := range linksCases {
		shared := testCase{
			name: "Links/" + linksCase.Name,
			request: valid(func(request *core.PluginVersionPublishRequest) {
				request.Exports, request.Links = json.RawMessage(`{}`), linksCase.Document
			}),
		}

		if linksCase.Refused == "" {
			shared.daoRequest = stored(func(request *dao.PluginVersionInsertRequest) {
				request.Exports, request.Links = json.RawMessage(`{}`), linksCase.Document
			})
		} else {
			shared.expectErr = core.ErrInvalidRequest
			shared.expectRefused = &core.FieldError{Path: linksCase.Refused, Rule: "pluginlinks"}
		}

		testCases = append(testCases, shared)
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			mockJSONKeys := coremocks.NewMockPluginProofServiceJSONKeys(t)

			if testCase.jsonKeysMock != nil {
				mockJSONKeys.EXPECT().
					VerifyProof(mock.Anything, mock.MatchedBy(func(request *servicejsonkeys.VerifyProofRequest) bool {
						return request.Proof == testCase.request.Proof
					})).
					RunAndReturn(func(
						_ context.Context, request *servicejsonkeys.VerifyProofRequest,
					) (*servicejsonkeys.APIKeyProof, error) {
						if testCase.jsonKeysMock.err != nil {
							return nil, testCase.jsonKeysMock.err
						}

						// JSON Keys decodes the claims of a proof into the value the service hands it.
						encoded, err := json.Marshal(testCase.jsonKeysMock.claims)
						if err != nil {
							panic(err)
						}

						err = json.Unmarshal(encoded, request.Claims)
						if err != nil {
							panic(err)
						}

						return &servicejsonkeys.APIKeyProof{KeyID: testCase.jsonKeysMock.keyID}, nil
					})
			}

			mockDao := coremocks.NewMockPluginVersionPublishDao(t)

			if testCase.daoRequest != nil {
				mockDao.EXPECT().
					Exec(mock.Anything, mock.MatchedBy(func(request *dao.PluginVersionInsertRequest) bool {
						expect := *testCase.daoRequest
						expect.Now = request.Now

						if !recent(request.Now) {
							t.Error("the service captures the instant of the publication")
						}

						// The registry keeps whole seconds, and PostgreSQL rounds what it is given: half the
						// time, an instant with a fraction would be stored after the publication happened.
						if !request.Now.Equal(request.Now.Truncate(time.Second)) || request.Now.After(time.Now()) {
							t.Error("the service stores a whole second that is not ahead of the clock")
						}

						return reflect.DeepEqual(&expect, request)
					})).
					Return(testCase.daoErr)
			}

			service := core.NewPluginVersionPublish(mockDao, mockJSONKeys)

			err := service.Exec(t.Context(), testCase.request)
			require.ErrorIs(t, err, testCase.expectErr)

			if testCase.expectFault {
				require.NotErrorIs(t, err, core.ErrInvalidRequest)
			}

			if testCase.expectRefused != nil {
				refused, ok := errors.AsType[*core.FieldError](err)
				require.True(t, ok)
				require.Equal(t, testCase.expectRefused, refused)
			}

			if testCase.expectField == "" {
				return
			}

			fields, ok := errors.AsType[validator.ValidationErrors](err)
			require.True(t, ok)
			require.Len(t, fields, 1)
			require.Equal(t, "PluginVersionPublishRequest."+testCase.expectField, fields[0].Namespace())
			require.Equal(t, testCase.expectRule, fields[0].Tag())
		})
	}

	// The cases above stand in for JSON Keys. These run its own verifier on a proof a key signed, so the
	// service reads the claims as a publisher writes them.
	const purpose = servicejsonkeys.APIKeyPurposePublishNarrativeEnginePlugin

	publisher := servicejsonkeystest.NewAPIKey(t, purpose)
	unknown := servicejsonkeystest.NewAPIKey(t, purpose)

	verifier, err := servicejsonkeys.NewAPIKeyVerifier(servicejsonkeystest.APIKeys{publisher}, purpose)
	require.NoError(t, err)

	signedCases := []struct {
		name string

		// key signs the proof of a request the publisher's key authenticated.
		key *servicejsonkeystest.APIKey

		// expectRefused is the field the refusal names, and the rule it breaks. Nil for a version the registry
		// takes.
		expectRefused *core.FieldError
	}{
		{name: "Success/Proof/Signed", key: publisher},
		// JSON Keys serves no such key, and refuses what it signed.
		{
			name: "Error/Proof/SignedByUnknownKey", key: unknown,
			expectRefused: &core.FieldError{Path: "proof", Rule: "pluginproof"},
		},
	}

	for _, testCase := range signedCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			token := testCase.key.Sign(t, servicejsonkeystest.TypProof, testCase.key.ProofClaims(proofClaims()))

			mockDao := coremocks.NewMockPluginVersionPublishDao(t)

			if testCase.expectRefused == nil {
				mockDao.EXPECT().
					Exec(mock.Anything, mock.MatchedBy(func(request *dao.PluginVersionInsertRequest) bool {
						return lo.FromPtr(request.Proof) == token && lo.FromPtr(request.APIKeyID) == publisher.ID
					})).
					Return(nil)
			}

			request := valid(func(request *core.PluginVersionPublishRequest) {
				request.Proof, request.APIKeyID = token, publisher.ID
			})

			err := core.NewPluginVersionPublish(mockDao, verifier).Exec(t.Context(), request)
			if testCase.expectRefused == nil {
				require.NoError(t, err)

				return
			}

			refused, ok := errors.AsType[*core.FieldError](err)
			require.True(t, ok)
			require.Equal(t, testCase.expectRefused, refused)
		})
	}
}
