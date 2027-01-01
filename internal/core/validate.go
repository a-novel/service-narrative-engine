package core

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"
	"github.com/go-playground/validator/v10/non-standard/validators"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

var validate = validator.New(validator.WithRequiredStructEnabled())

// ErrInvalidRequest is returned by a service Exec when its request fails struct validation.
var ErrInvalidRequest = errors.New("invalid request")

// inSet returns a validation that reports whether a string is one of set.
func inSet[T ~string](set []T) validator.Func {
	return func(fl validator.FieldLevel) bool {
		return slices.Contains(set, T(fl.Field().String()))
	}
}

// validateProjectLabel reports whether a genre of a project holds no whitespace at either end and no NUL, which
// the database driver drops on write. The package registers it as the "projectlabel" struct tag.
func validateProjectLabel(fl validator.FieldLevel) bool {
	label := fl.Field().String()

	return strings.TrimSpace(label) == label && !strings.ContainsRune(label, 0)
}

// projectTagRune lists what a word of a project tag starts with: a lowercase, modifier or caseless letter, or a digit.
const projectTagRune = `\p{Ll}\p{Lm}\p{Lo}\p{Nd}`

// projectTagWord matches a word of a project tag: a letter or digit, then the marks and zero-width joiners inside it,
// ending on a letter, a digit or a mark.
const projectTagWord = `[` + projectTagRune + `]` +
	`(?:[` + projectTagRune + `\p{M}\x{200C}\x{200D}]*[` + projectTagRune + `\p{M}])?`

// projectTagPattern matches a tag of a project in lower kebab case: words joined by single hyphens.
var projectTagPattern = regexp.MustCompile(`^` + projectTagWord + `(?:-` + projectTagWord + `)*$`)

// validateProjectTag reports whether a tag of a project is in lower kebab case, as "années-50" is: words from any
// script joined by single hyphens. A word starts with a lowercase, modifier or caseless letter or a digit, and holds
// the marks and zero-width joiners its script writes inside words, as Thai, Hindi or Persian do, so a mark or joiner
// left alone, as an emoji's variation selector is, makes no tag. The tag must be precomposed (NFC), so an accented
// letter has a single spelling. The package registers it as the "projecttag" struct tag.
func validateProjectTag(fl validator.FieldLevel) bool {
	tag := fl.Field().String()

	return projectTagPattern.MatchString(tag) && norm.NFC.IsNormalString(tag)
}

// logoChecksumPattern matches the checksum of a logo: a SHA-256 in lowercase hex.
var logoChecksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// validateLogoChecksum reports whether a string is the checksum of a logo: a SHA-256 in lowercase hex, as a project
// carries it. The package registers it as the "logochecksum" struct tag.
func validateLogoChecksum(fl validator.FieldLevel) bool {
	return logoChecksumPattern.MatchString(fl.Field().String())
}

// validateInstant reports whether a string is an RFC 3339 instant PostgreSQL accepts: a year from 1, at an
// offset under 16 hours. The package registers it as the "instant" struct tag.
func validateInstant(fl validator.FieldLevel) bool {
	instant, err := time.Parse(time.RFC3339, fl.Field().String())
	_, offset := instant.Zone()

	return err == nil && instant.Year() >= 1 && offset > -16*60*60 && offset < 16*60*60
}

// validatePluginVersion reports whether a string is a version the registry can hold, as [parsePluginVersion]
// reads it. The package registers it as the "pluginversion" struct tag.
func validatePluginVersion(fl validator.FieldLevel) bool {
	// FIXME: return the reason once a validation can. A validator.Func only answers yes or no, so what
	// parsePluginVersion says of a refused version is dropped here (go-playground/validator#1278).
	_, err := parsePluginVersion(fl.Field().String())

	return err == nil
}

// The JSON Schema keywords that hold subschemas, by the shape draft 2020-12 gives their value. A subschema is
// a JSON object or a boolean. A validator fails on another shape, or applies it its own way: one throws on an
// "allOf" that holds an object, and refuses every value under a "not" that holds a list.
var (
	// pluginSchemaKeywords lists the keywords whose value is one subschema.
	pluginSchemaKeywords = []string{
		"additionalProperties", "contains", "contentSchema", "else", "if", "items", "not", "propertyNames", "then",
		"unevaluatedItems", "unevaluatedProperties",
	}
	// pluginSchemaListKeywords lists the keywords whose value is a list of subschemas, of one at least.
	pluginSchemaListKeywords = []string{"allOf", "anyOf", "oneOf", "prefixItems"}
	// pluginSchemaMapKeywords lists the keywords whose value maps names to subschemas.
	pluginSchemaMapKeywords = []string{"$defs", "dependentSchemas", "patternProperties", "properties"}
)

// pluginSchemaObjectKeywords lists the keywords under which a subschema may hold a JSON object: a subschema,
// subschemas by name, or data under the last three. A validator reads an object under any other keyword as
// a subschema, which this check does not read: an "$anchor" in it takes the place of one the schema declares,
// and a "$ref" then leads there.
var pluginSchemaObjectKeywords = slices.Concat(
	pluginSchemaKeywords, pluginSchemaMapKeywords, []string{"default", "const", "dependentRequired"},
)

// pluginSchemaRefused lists the JSON Schema keywords a subschema of a plugin's schema cannot use, whatever
// they hold. Draft 2020-12 lacks the two recursive ones, some validators lack the two dynamic ones, and
// validators disagree on formats. "$schema" declares a dialect, and "$id", and "id" before draft 2020-12,
// name a schema and move the base a "$ref" resolves against: only the root may hold one of the three, and
// [validatePluginSchema] reads the root without them. Draft 2020-12 dropped the last three, which held
// subschemas, and a validator may still apply them.
var pluginSchemaRefused = []string{
	"$dynamicRef", "$dynamicAnchor", "$recursiveRef", "$recursiveAnchor", "format", "$schema", "$id", "id",
	"additionalItems", "definitions", "dependencies",
}

// pluginSchemaDialect is the only "$schema" the root of a plugin's schema may declare: JSON Schema 2020-12.
const pluginSchemaDialect = "https://json-schema.org/draft/2020-12/schema"

// pluginSchemaTypes lists the names "type" takes (JSON Schema 2020-12, Validation, section 6.1.1).
var pluginSchemaTypes = []string{"array", "boolean", "integer", "null", "number", "object", "string"}

// pluginSchemaValues maps each keyword whose value has one type to the check of that type, as the meta-schemas
// of JSON Schema 2020-12 give it. A host may throw on another type, or read it its own way. A keyword it does
// not list is an annotation, and holds any value that is no JSON object.
//
// A "pattern", as a name of "patternProperties", is a string this check does not compile. Go compiles RE2,
// where a host compiles ECMAScript: this check would refuse "(?<=a)b", which every host takes. The kit
// compiles both with the engine of the hosts.
var pluginSchemaValues = map[string]func(value any) bool{
	"type": isPluginSchemaType,
	"enum": isJSON[[]any], "examples": isJSON[[]any],

	"multipleOf": isJSONPositive,

	"maximum": isJSON[float64], "exclusiveMaximum": isJSON[float64],
	"minimum": isJSON[float64], "exclusiveMinimum": isJSON[float64],

	"maxLength": isJSONCount, "minLength": isJSONCount,
	"maxItems": isJSONCount, "minItems": isJSONCount,
	"maxContains": isJSONCount, "minContains": isJSONCount,
	"maxProperties": isJSONCount, "minProperties": isJSONCount,

	"uniqueItems": isJSON[bool], "deprecated": isJSON[bool], "readOnly": isJSON[bool], "writeOnly": isJSON[bool],

	"required":          isJSONUniqueStrings,
	"dependentRequired": isPluginDependentRequired,

	"pattern": isJSON[string], "title": isJSON[string], "description": isJSON[string], "$comment": isJSON[string],
	"contentEncoding": isJSON[string], "contentMediaType": isJSON[string],
}

// pluginSchemaNames maps the keywords that name a subschema to the pattern their value follows. A subschema
// that uses one holds it as a string its pattern matches.
var pluginSchemaNames = map[string]*regexp.Regexp{
	// "#", then only the characters a URI fragment holds without percent-encoding (RFC 3986, section 3.5).
	// Readers disagree on an encoded character: one decodes "%2F" into the slash that splits a JSON Pointer,
	// another keeps it inside a token. Without "%", each of them reads the same text.
	"$ref": regexp.MustCompile(`^#[A-Za-z0-9._~!$&'()*+,;=:@/?-]*$`),
	// The grammar of an anchor (JSON Schema 2020-12, Core, section 8.2.2).
	"$anchor": regexp.MustCompile(`^[A-Za-z_][-A-Za-z0-9._]*$`),
}

// validatePluginSchema reports whether a JSON document is a schema every host of a plugin reads alike: a JSON
// object whose subschemas use no keyword of [pluginSchemaRefused], hold their own subschemas in the shape
// JSON Schema 2020-12 gives each keyword and no other JSON object but data, hold each keyword of
// [pluginSchemaValues] with a value of its type, each have an "$anchor" of their own or none, and reference
// the schema or one of its subschemas alone, as [pluginReferenceResolves] tells. The package registers it as
// the "pluginschema" struct tag.
//
// It reads the subschemas by keyword, so a property named after a keyword, or the content of a default, is
// never read as a schema. No "$ref" names either: a host would read as a schema what this check skipped. It
// does not compile the schema: this validator reads a pattern as RE2, where a host reads it as ECMAScript.
func validatePluginSchema(fl validator.FieldLevel) bool {
	var schema map[string]any

	err := json.Unmarshal(fl.Field().Bytes(), &schema)
	if err != nil || schema == nil {
		return false
	}

	if dialect, declared := schema["$schema"]; declared && dialect != pluginSchemaDialect {
		return false
	}

	// The root may declare its dialect and name itself: every "$ref" of the schema resolves against that one
	// base.
	delete(schema, "$schema")
	delete(schema, "$id")
	delete(schema, "id")

	var (
		refs     []string
		anchored int
	)

	anchors := map[string]struct{}{}

	// The depth of a schema comes from the request, so what its keywords hold waits on a stack, with no
	// recursion.
	pending := []any{schema}

	for len(pending) > 0 {
		held := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		// A boolean subschema holds no keyword.
		if _, isBoolean := held.(bool); isBoolean {
			continue
		}

		subschema, isObject := held.(map[string]any)
		if !isObject || !pluginSubschemaAllowed(subschema) {
			return false
		}

		if ref, ok := subschema["$ref"].(string); ok {
			refs = append(refs, ref)
		}

		if anchor, ok := subschema["$anchor"].(string); ok {
			anchored++
			anchors[anchor] = struct{}{}
		}

		pending = appendPluginSubschemas(pending, subschema)
	}

	// JSON Schema leaves an anchor two subschemas share undefined: a host may follow it to either.
	if anchored != len(anchors) {
		return false
	}

	// A "$ref" may name an anchor read after it, so the references wait for the end of the walk.
	for _, ref := range refs {
		if !pluginReferenceResolves(schema, anchors, ref) {
			return false
		}
	}

	return true
}

// pluginSubschemaAllowed reports whether one subschema of a plugin's schema, its own subschemas aside, keeps
// to what [validatePluginSchema] allows. Its "$ref" and its "$anchor" follow [pluginSchemaNames], and
// [pluginReferenceResolves] checks what the "$ref" names.
func pluginSubschemaAllowed(subschema map[string]any) bool {
	for keyword, pattern := range pluginSchemaNames {
		value, used := subschema[keyword]
		if !used {
			continue
		}

		name, isString := value.(string)
		if !isString || !pattern.MatchString(name) {
			return false
		}
	}

	for _, keyword := range pluginSchemaRefused {
		if _, ok := subschema[keyword]; ok {
			return false
		}
	}

	return pluginSubschemaShaped(subschema)
}

// pluginSubschemaShaped reports whether the keywords of one subschema hold the shapes [validatePluginSchema]
// allows: a JSON object under a keyword of [pluginSchemaObjectKeywords] alone, a value of its type under a
// keyword of [pluginSchemaValues], and several subschemas as a list of one at least, or by name.
// [validatePluginSchema] reads each of those subschemas in its turn.
func pluginSubschemaShaped(subschema map[string]any) bool {
	for keyword, value := range subschema {
		if _, isObject := value.(map[string]any); isObject && !slices.Contains(pluginSchemaObjectKeywords, keyword) {
			return false
		}

		if holds, typed := pluginSchemaValues[keyword]; typed && !holds(value) {
			return false
		}
	}

	for _, keyword := range pluginSchemaListKeywords {
		subschemas, _ := subschema[keyword].([]any)
		if _, used := subschema[keyword]; used && len(subschemas) == 0 {
			return false
		}
	}

	for _, keyword := range pluginSchemaMapKeywords {
		_, isObject := subschema[keyword].(map[string]any)
		if _, used := subschema[keyword]; used && !isObject {
			return false
		}
	}

	return true
}

// isJSON reports whether a decoded JSON value has the Go type T: a string, a bool, a float64 for a number, or
// a []any for an array.
func isJSON[T any](value any) bool {
	_, isT := value.(T)

	return isT
}

// isJSONPositive reports whether a decoded JSON value is a number above zero.
func isJSONPositive(value any) bool {
	number, isNumber := value.(float64)

	return isNumber && number > 0
}

// isJSONCount reports whether a decoded JSON value is a non-negative integer, as JSON Schema 2020-12 defines
// one: a number without a fractional part, so 1.0 is one.
func isJSONCount(value any) bool {
	number, isNumber := value.(float64)

	return isNumber && number >= 0 && number == math.Trunc(number)
}

// isJSONUniqueStrings reports whether a decoded JSON value is an array of strings that holds none twice.
func isJSONUniqueStrings(value any) bool {
	list, isList := value.([]any)
	seen := make(map[string]struct{}, len(list))

	for _, item := range list {
		text, isString := item.(string)
		if _, twice := seen[text]; !isString || twice {
			return false
		}

		seen[text] = struct{}{}
	}

	return isList
}

// isPluginSchemaType reports whether a decoded JSON value is what "type" takes: a name of [pluginSchemaTypes],
// or an array of one at least that holds none twice.
func isPluginSchemaType(value any) bool {
	names, isList := value.([]any)
	if !isList {
		names = []any{value}
	}

	for _, name := range names {
		if text, _ := name.(string); !slices.Contains(pluginSchemaTypes, text) {
			return false
		}
	}

	return len(names) > 0 && isJSONUniqueStrings(names)
}

// isPluginDependentRequired reports whether a decoded JSON value is what "dependentRequired" takes: an object
// that maps each name to an array of names that holds none twice.
func isPluginDependentRequired(value any) bool {
	required, isObject := value.(map[string]any)

	for _, names := range required {
		if !isJSONUniqueStrings(names) {
			return false
		}
	}

	return isObject
}

// jsonPointerPattern matches a JSON Pointer (RFC 6901): tokens that each follow a slash, or nothing.
var jsonPointerPattern = regexp.MustCompile(`^(/([^/~]|~[01])*)*$`)

// jsonPointerEscapes turns the two escapes of a JSON Pointer token back into the characters they stand for
// (RFC 6901, section 4).
var jsonPointerEscapes = strings.NewReplacer("~1", "/", "~0", "~")

// pluginReferenceResolves reports whether a "$ref" [pluginSchemaNames] matches names the schema of a plugin or
// one of its subschemas. After the "#", a JSON Pointer names the subschema it leads to (RFC 6901, section 6),
// and the empty one the schema. Any other text names the subschema that declares it as its "$anchor", which
// anchors lists. The text holds no percent-encoding, so there is nothing to decode.
func pluginReferenceResolves(schema map[string]any, anchors map[string]struct{}, ref string) bool {
	fragment := strings.TrimPrefix(ref, "#")

	if jsonPointerPattern.MatchString(fragment) {
		return pluginSubschemaAt(schema, fragment)
	}

	_, isAnchor := anchors[fragment]

	return isAnchor
}

// pluginSubschemasByName is the value of a keyword of [pluginSchemaMapKeywords]. A subschema is a JSON object
// too, so the type tells them apart: a JSON Pointer steps through the names to reach a subschema, and names
// none when it stops on them.
type pluginSubschemasByName map[string]any

// pluginSubschemaAt reports whether a JSON Pointer leads from the schema of a plugin to one of its subschemas,
// or is empty and names the schema. [validatePluginSchema] calls it once its walk has held each keyword to
// its shape, so a list on the way is the value of a keyword of [pluginSchemaListKeywords].
//
// It follows the pointer through the schema from the root, and keeps no pointer for each subschema: a schema
// nested 10000 deep under additionalProperties weighs 250 KB, and the pointers of its subschemas 1 GB.
func pluginSubschemaAt(schema map[string]any, pointer string) bool {
	if pointer == "" {
		return true
	}

	var held any = schema

	for token := range strings.SplitSeq(pointer[len("/"):], "/") {
		held = pluginSubschemaStep(held, jsonPointerEscapes.Replace(token))
	}

	switch held.(type) {
	case map[string]any, bool:
		return true
	default:
		return false
	}
}

// pluginSubschemaStep follows one token of a JSON Pointer from held: a subschema, or the subschemas of one of
// its keywords. It returns what the token names there, and nil when that is nothing [appendPluginSubschemas]
// appends: the pointer then leads to no subschema.
func pluginSubschemaStep(held any, token string) any {
	switch held := held.(type) {
	case pluginSubschemasByName:
		return held[token]
	case []any:
		// An index has one spelling: no sign, and no leading zero (RFC 6901, section 4).
		index, err := strconv.ParseUint(token, decimal, 0)
		if err != nil || index >= uint64(len(held)) || strconv.FormatUint(index, decimal) != token {
			return nil
		}

		return held[index]
	case map[string]any:
		return pluginKeywordSubschemas(held, token)
	default:
		// A boolean subschema holds no keyword, and no other value is a subschema.
		return nil
	}
}

// pluginKeywordSubschemas returns what a keyword of a subschema holds: one subschema, or several by name or
// in a list. It returns nil for a keyword that holds no subschema.
func pluginKeywordSubschemas(subschema map[string]any, keyword string) any {
	value := subschema[keyword]

	switch {
	case slices.Contains(pluginSchemaMapKeywords, keyword):
		named, _ := value.(map[string]any)

		return pluginSubschemasByName(named)
	case slices.Contains(pluginSchemaKeywords, keyword), slices.Contains(pluginSchemaListKeywords, keyword):
		return value
	default:
		return nil
	}
}

// appendPluginSubschemas appends to pending what a schema holds under its own keywords: one value, each
// item of a list, or each value of the names. [validatePluginSchema] refuses any of them that is no subschema
// once it reads it.
func appendPluginSubschemas(pending []any, schema map[string]any) []any {
	for _, keyword := range pluginSchemaKeywords {
		if subschema, used := schema[keyword]; used {
			pending = append(pending, subschema)
		}
	}

	for _, keyword := range pluginSchemaListKeywords {
		subschemas, _ := schema[keyword].([]any)
		pending = append(pending, subschemas...)
	}

	for _, keyword := range pluginSchemaMapKeywords {
		subschemas, _ := schema[keyword].(map[string]any)
		pending = slices.AppendSeq(pending, maps.Values(subschemas))
	}

	return pending
}

// jsonShape is the shape of a JSON value: an object that holds members and no other, or a string.
type jsonShape struct {
	// members holds the shape of each member of an object. Nil for a string.
	members map[string]jsonShape
	// optional marks a member its object may leave out.
	optional bool

	// pattern is what a string matches. Nil when it follows none.
	pattern *regexp.Regexp
}

// broken returns the first place where a JSON value breaks the shape, as a path from the value such as
// ".steps.id", and false when the value follows it. A member the shape lacks has the sender's name, which
// [pathKey] writes when it could read as a longer path.
func (shape jsonShape) broken(value any) (string, bool) {
	if shape.members == nil {
		text, isString := value.(string)

		return "", !isString || (shape.pattern != nil && !shape.pattern.MatchString(text))
	}

	object, isObject := value.(map[string]any)
	if !isObject {
		return "", true
	}

	// Go randomizes the order of a map, and the first broken member is the one reported.
	for _, name := range slices.Sorted(maps.Keys(object)) {
		if _, known := shape.members[name]; known {
			continue
		}

		if plainNamePattern.MatchString(name) {
			return "." + name, true
		}

		return pathKey(name), true
	}

	for _, name := range slices.Sorted(maps.Keys(shape.members)) {
		member := shape.members[name]

		held, isHeld := object[name]
		if !isHeld && member.optional {
			continue
		}

		if place, broken := member.broken(held); broken {
			return "." + name + place, true
		}
	}

	return "", false
}

// pluginTargetPattern matches the name items are addressed under, the name of an export among them. A link
// addresses an item as "<name>/<id>", so a name holds no slash.
var pluginTargetPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// pluginPathPattern matches the path to items in the content: "$", then member names and "[*]", a subset of
// JSONPath (RFC 9535).
var pluginPathPattern = regexp.MustCompile(`^\$(\.[A-Za-z_][A-Za-z0-9_]*|\[\*\])*$`)

// pluginSelectMember names the member that holds the path to items, in an export and in a rule.
const pluginSelectMember = "select"

// pluginExportShape is the shape of an export, one named list of linkable items.
var pluginExportShape = jsonShape{members: map[string]jsonShape{
	// The translation key of the export's display name.
	"name": {},
	// The path to the exported items.
	pluginSelectMember: {pattern: pluginPathPattern},
	// The JSON Pointer to the identifier inside each item.
	"id": {pattern: jsonPointerPattern},
	// The JSON Pointer to the label inside each item.
	"label": {pattern: jsonPointerPattern},
}}

// pluginRuleShape is the shape of a rule, which derives dynamic links from the content of an instance.
var pluginRuleShape = jsonShape{members: map[string]jsonShape{
	// The kind of the rule, from a closed list. A sequence orders its steps as the arrays of the content hold
	// them.
	"rule": {pattern: regexp.MustCompile(`^sequence$`)},
	// The items the rule orders.
	"steps": {members: map[string]jsonShape{
		// The path to the steps. Its "[*]" reaches the items of an array alone, since an object keeps its
		// members in no order: a host that reads the content skips the steps an object holds.
		pluginSelectMember: {pattern: pluginPathPattern},
		// The JSON Pointer to the identifier inside each step.
		"id": {pattern: jsonPointerPattern},
		// The name the steps are addressed under.
		"target": {pattern: pluginTargetPattern},
	}},
	// The items inside each step, addressed under it.
	"parts": {optional: true, members: map[string]jsonShape{
		// The path to the parts, from their step.
		pluginSelectMember: {pattern: pluginPathPattern},
		// The JSON Pointer to the identifier inside each part.
		"id": {pattern: jsonPointerPattern},
	}},
}}

// validatePluginExports reports whether a JSON document holds the exports of a plugin, the lists of linkable
// items an instance exposes: a JSON object that maps each name [pluginTargetPattern] matches to an export of
// [pluginExportShape]. The package registers it as the "pluginexports" struct tag.
func validatePluginExports(fl validator.FieldLevel) bool {
	var exports map[string]any

	err := json.Unmarshal(fl.Field().Bytes(), &exports)
	if err != nil || exports == nil {
		return false
	}

	for name, export := range exports {
		_, broken := pluginExportShape.broken(export)
		if broken || !pluginTargetPattern.MatchString(name) {
			return false
		}
	}

	return true
}

// isPluginLanguage reports whether a text is the BCP 47 tag of a language in its canonical spelling, as "fr-FR" is.
// The registry keys a translation by the text of its language, so each language has one spelling there: neither
// "FR", nor "fr_fr", nor "iw", which the tag "he" replaced.
func isPluginLanguage(text string) bool {
	tag, err := language.Parse(text)

	return err == nil && tag.String() == text
}

// validatePluginEnglish reports whether the translations of a plugin, a map by language, hold
// [PluginLanguageEnglish]. The package registers it as the "pluginenglish" struct tag.
func validatePluginEnglish(fl validator.FieldLevel) bool {
	return fl.Field().MapIndex(reflect.ValueOf(PluginLanguageEnglish)).IsValid()
}

// validateJSONObject reports whether a JSON document is an object. The package registers it as the
// "jsonobject" struct tag.
func validateJSONObject(fl validator.FieldLevel) bool {
	var object map[string]json.RawMessage

	err := json.Unmarshal(fl.Field().Bytes(), &object)

	return err == nil && object != nil
}

// validateMaxBytes reports whether a JSON document takes at most as many bytes as the tag says, as the database
// stores it. The package registers it as the "maxbytes" struct tag, for the tags after it to decode none past the cap.
func validateMaxBytes(fl validator.FieldLevel) bool {
	bytesMax, err := strconv.Atoi(fl.Param())

	return err == nil && readDocument(fl.Field().Bytes()).stored <= bytesMax
}

// validateNoNul reports whether a text holds no NUL character, which PostgreSQL stores in no text. The package
// registers it as the "nonul" struct tag, the rule a document breaks for the same character.
func validateNoNul(fl validator.FieldLevel) bool {
	return !strings.ContainsRune(fl.Field().String(), 0)
}

// The rules a [FieldError] names, beside the tags of the validator.
const (
	// ruleMax refuses a list that holds more items, or a text more characters, than its cap.
	ruleMax = "max"
	// ruleMaxBytes refuses a text or a document over its cap, in bytes. A document counts as the database stores it.
	ruleMaxBytes = "maxbytes"
	// ruleMaxDepth refuses a document that nests its arrays and objects deeper than its cap.
	ruleMaxDepth = "maxdepth"
	// ruleMaxDigits refuses a document that holds a number of more than [documentDigitsMax] digits, written
	// in full.
	ruleMaxDigits = "maxdigits"
	// ruleJSON refuses a document that is not JSON in UTF-8.
	ruleJSON = "json"
	// ruleNoNul refuses a document whose strings hold the NUL character.
	ruleNoNul = "nonul"
	// ruleNoLoneSurrogate refuses a document whose strings hold one half of a surrogate pair without the other.
	ruleNoLoneSurrogate = "nolonesurrogate"
	// rulePluginLanguage refuses a name of translations that is not a language in its one spelling.
	rulePluginLanguage = "pluginlanguage"
	// ruleUniqueNames refuses a document of a plugin version with an object that repeats a name.
	ruleUniqueNames = "uniquenames"
	// ruleUnique refuses an item of a list that names what an earlier item names.
	ruleUnique = "unique"
	// rulePluginPublished refuses a version of a plugin the registry does not hold.
	rulePluginPublished = "pluginpublished"
	// rulePluginLinks refuses the rules of a version that do not have their shape, or that address the items of an
	// export and select others.
	rulePluginLinks = "pluginlinks"
	// rulePluginProof refuses a proof that does not vouch for its version.
	rulePluginProof = "pluginproof"
)

// FieldError is returned when a field of a request breaks a rule the validator's tags cannot hold, such as a
// cap the configuration sets, a check over a whole document, or a check against what the registry holds. It
// wraps [ErrInvalidRequest].
type FieldError struct {
	// Path locates the field in the request, in lower camel case, as "instances[2].content" does. [pathKey] writes
	// a name the sender chose.
	Path string
	// Rule names the rule the field broke, as a validator tag names its own.
	Rule string
}

func (err *FieldError) Error() string {
	return err.Path + " breaks the " + err.Rule + " rule"
}

func (err *FieldError) Unwrap() error {
	return ErrInvalidRequest
}

// plainNamePattern matches a name that reads as one step of a path: not empty, and without a delimiter of a path, a
// quote, a backslash or a control character.
var plainNamePattern = regexp.MustCompile(`^[^.\[\]"\\\p{Cc}]+$`)

// pathKey returns a name the sender chose as the path of a [FieldError] writes it, between brackets: "[order]". A
// name [plainNamePattern] does not match is a JSON string there, as in `["steps.select"]`, so no two places share a
// path. The string escapes what JSON.stringify does, for a client to write the same path.
func pathKey(name string) string {
	if plainNamePattern.MatchString(name) {
		return "[" + name + "]"
	}

	// The name was decoded from JSON, so it is UTF-8, the one thing a JSON string cannot do without.
	quoted, _ := jsontext.AppendQuote(nil, name)

	return "[" + string(quoted) + "]"
}

// How many bytes an escape of a JSON string spans, from its backslash.
const (
	// plainEscapeWidth spans the backslash and one byte, which may be a quote.
	plainEscapeWidth = len(`\"`)
	// unitEscapeWidth spans a \u escape, which spells one UTF-16 code unit in four hex digits.
	unitEscapeWidth = len(`\u0000`)
	// pairEscapeWidth spans a surrogate pair: two \u escapes, the high half then the low one.
	pairEscapeWidth = len(`\ud83d\ude00`)
)

// escapedUnit returns the UTF-16 code unit a \u escape spells, and false unless text starts with one.
func escapedUnit(text []byte) (rune, bool) {
	if len(text) < unitEscapeWidth || text[0] != '\\' || text[1] != 'u' {
		return 0, false
	}

	unit, err := strconv.ParseUint(string(text[len(`\u`):unitEscapeWidth]), 16, 16)

	return rune(unit), err == nil
}

// storedWidth returns how many bytes the database writes a character of a string in. It writes a quote, a backslash and
// the control characters JSON gives a short escape in two bytes, any other control character as a \u escape, and the
// rest in UTF-8, whatever escape the sender chose.
func storedWidth(char rune) int {
	switch char {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return plainEscapeWidth
	}

	if char < ' ' {
		return unitEscapeWidth
	}

	return utf8.RuneLen(char)
}

// readEscape reads the escape text starts with. It returns how many bytes the escape spans, how many the database
// writes its character in, and the rule it breaks, if any.
//
// A \u escape spells one UTF-16 code unit, and JSON takes any (RFC 8259, section 7). PostgreSQL stores neither
// NUL nor half of a surrogate pair in a jsonb value, and an escape is the only spelling of either: a raw NUL
// is no JSON, and a raw surrogate no UTF-8.
func readEscape(text []byte) (int, int, string) {
	unit, ok := escapedUnit(text)

	switch {
	// The one short escape of a character the database writes without one.
	case bytes.HasPrefix(text, []byte(`\/`)):
		return plainEscapeWidth, storedWidth('/'), ""
	case !ok:
		return plainEscapeWidth, plainEscapeWidth, ""
	case unit == 0:
		return unitEscapeWidth, unitEscapeWidth, ruleNoNul
	case !utf16.IsSurrogate(unit):
		return unitEscapeWidth, storedWidth(unit), ""
	}

	low, _ := escapedUnit(text[unitEscapeWidth:])

	char := utf16.DecodeRune(unit, low)
	if char == unicode.ReplacementChar {
		return unitEscapeWidth, unitEscapeWidth, ruleNoLoneSurrogate
	}

	return pairEscapeWidth, storedWidth(char), ""
}

// documentDigitsMax caps the digits of a number of a document, written in full. PostgreSQL stores a number of
// a jsonb value without its exponent, as a numeric: 16383 digits at most past the decimal point, and more
// before it.
//
// The cap counts every digit of the number, on either side of the point, so it also refuses the few longer
// numbers PostgreSQL would store. Every number an IEEE 754 double holds passes.
const documentDigitsMax = 16383

// decimal is the base JSON writes a number in, and a JSON Pointer an index.
const decimal = 10

// readNumber reads the number text starts with. It returns how many bytes the number spans, how many digits
// it holds, and its exponent without its sign: how many more digits the number takes written in full. JSON
// bounds neither (RFC 8259, section 6).
func readNumber(text []byte) (int, int, int) {
	var (
		width, digits, exponent int
		inExponent              bool
	)

	for ; width < len(text); width++ {
		switch char := text[width]; {
		case char == 'e' || char == 'E':
			inExponent = true
		case char == '+' || char == '-' || char == '.':
		case char < '0' || char > '9':
			return width, digits, exponent
		case !inExponent:
			digits++
		// Past the cap the exponent stops growing, so none overflows the count.
		case exponent <= documentDigitsMax:
			exponent = exponent*decimal + int(char-'0')
		}
	}

	return width, digits, exponent
}

// documentShape is what one reading of a JSON document finds.
type documentShape struct {
	// depth is how deep the document nests its arrays and objects.
	depth int
	// stored is how many bytes the document takes once stored. The database writes one space after each comma and
	// each colon and no other whitespace, each character of a string in its [storedWidth], and each number in full.
	//
	// The count is above the stored size in three cases alone: an exponent, which adds that many digits at most, a
	// name an object repeats, which the database stores once, and -0, which it stores without its sign.
	stored int
	// broken is the first rule a string or a number of the document breaks, if any.
	broken string
}

// readDocument reads a JSON document once, for what the standard library does not check and PostgreSQL does.
//
// It follows the depth with a counter and no stack, since JSON closes what it opens. A text that is not JSON
// yields values that mean nothing, and never a fault.
func readDocument(document []byte) documentShape {
	var (
		shape    = documentShape{stored: len(document)}
		depth    int
		inString bool
	)

	for index := 0; index < len(document); index++ {
		switch char := document[index]; {
		case inString && char == '\\':
			width, stored, rule := readEscape(document[index:])
			shape.broken = cmp.Or(shape.broken, rule)
			shape.stored += stored - width
			index += width - 1
		case char == '"':
			inString = !inString
		case inString:
		case char == ' ' || char == '\t' || char == '\n' || char == '\r':
			shape.stored--
		case char == ',' || char == ':':
			shape.stored++
		case char == '{' || char == '[':
			depth++
			shape.depth = max(shape.depth, depth)
		case char == '}' || char == ']':
			depth--
		case char == '-' || char >= '0' && char <= '9':
			width, digits, exponent := readNumber(document[index:])
			if digits+exponent > documentDigitsMax {
				shape.broken = cmp.Or(shape.broken, ruleMaxDigits)
			}

			shape.stored += exponent
			index += width - 1
		}
	}

	return shape
}

// checkDocument returns a [FieldError] at path unless document is JSON in UTF-8 (RFC 8259, section 8.1) that
// PostgreSQL stores, within the caps: nested depthMax levels at most, and of bytesMax bytes at most as the database
// stores it, however it was sent. PostgreSQL stores no NUL character, no half of a surrogate pair, and no number of
// more than [documentDigitsMax] digits. The check reads nothing else of the document: what the document means is the
// client's to check.
func checkDocument(path string, document json.RawMessage, bytesMax, depthMax int) error {
	// The depth comes first: the standard library refuses a document nested past its own limit as if it were
	// not JSON.
	shape := readDocument(document)

	switch {
	case shape.depth > depthMax:
		return &FieldError{Path: path, Rule: ruleMaxDepth}
	// The standard library takes any bytes inside a string, and the database driver would replace the ones
	// that are not UTF-8.
	case !json.Valid(document) || !utf8.Valid(document):
		return &FieldError{Path: path, Rule: ruleJSON}
	case shape.broken != "":
		return &FieldError{Path: path, Rule: shape.broken}
	case shape.stored > bytesMax:
		return &FieldError{Path: path, Rule: ruleMaxBytes}
	}

	return nil
}

func init() {
	validations := map[string]validator.Func{
		"notblank":      validators.NotBlank,
		"language":      inSet(ProjectLanguages),
		"projectlabel":  validateProjectLabel,
		"projecttag":    validateProjectTag,
		"logochecksum":  validateLogoChecksum,
		"instant":       validateInstant,
		"pluginversion": validatePluginVersion,
		"pluginmodule":  inSet([]PluginModuleKind{PluginModuleUI, PluginModuleMigration}),
		"pluginschema":  validatePluginSchema,
		"pluginexports": validatePluginExports,
		"pluginenglish": validatePluginEnglish,
		"jsonobject":    validateJSONObject,
		ruleNoNul:       validateNoNul,
		ruleMaxBytes:    validateMaxBytes,
	}

	for tag, fn := range validations {
		err := validate.RegisterValidation(tag, fn)
		if err != nil {
			panic(err)
		}
	}
}
