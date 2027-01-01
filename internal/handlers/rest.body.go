package handlers

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"

	"github.com/a-novel-kit/golib/httpf"
)

// decodeClosedJSON decodes as [httpf.DecodeJSON] does, and also returns an error when body holds a name destination
// does not declare, spelled exactly, or holds one name of an object twice, at any depth. Use it where a value dropped
// in silence is lost for good, such as a write its caller cannot send again.
//
// Only a struct declares its names. A map takes any name, once, and a value that decodes itself, such as a
// [json.RawMessage], keeps its own rules.
//
// golib's DecodeClosedJSON replaces this copy after the next golib release.
func decodeClosedJSON(body io.Reader, destination any) error {
	return httpf.DecodeJSON(body, &closedBody{destination: destination})
}

// closedBody decodes itself into destination by [closedRules]. [httpf.DecodeJSON] still reads the body and names its
// errors.
type closedBody struct {
	destination any
}

func (body *closedBody) UnmarshalJSON(data []byte) error {
	err := jsonv2.Unmarshal(data, body.destination, closedRules)
	// Unwrapped, it would become a [json.SyntaxError] that no longer says which name repeats.
	if errors.Is(err, jsontext.ErrDuplicateName) {
		return fmt.Errorf("json: %w", err)
	}

	return err
}

// closedRules is encoding/json's rules, except that a struct takes the names it declares alone, spelled exactly, and
// that no object repeats a name.
var closedRules = jsonv2.JoinOptions(
	json.DefaultOptionsV1(),
	jsonv2.MatchCaseInsensitiveNames(false),
	jsonv2.RejectUnknownMembers(true),
	jsontext.AllowDuplicateNames(false),
	jsonv2.WithUnmarshalers(jsonv2.JoinUnmarshalers(
		jsonv2.UnmarshalFromFunc(unmarshalOwnRules[json.Unmarshaler]),
		jsonv2.UnmarshalFromFunc(unmarshalOwnRules[jsonv2.UnmarshalerFrom]),
	)),
	// Legacy errors come with a check of all the data first, which refuses a name repeated inside a raw message. The
	// decoder that holds the body turns these errors into legacy ones.
	json.ReportErrorsWithLegacySemantics(false),
)

// unmarshalOwnRules lets a value that decodes itself match and repeat names as encoding/json does, whichever interface
// it does so through. Only an object or an array holds names. Any other value takes the default path, as a map key
// must: the decoder refuses a change of rules where it expects a name.
func unmarshalOwnRules[Value any](decoder *jsontext.Decoder, value Value) error {
	kind := decoder.PeekKind()
	if kind != jsontext.KindBeginObject && kind != jsontext.KindBeginArray {
		return errors.ErrUnsupported
	}

	return jsonv2.UnmarshalDecode(decoder, value,
		jsonv2.MatchCaseInsensitiveNames(true),
		jsontext.AllowDuplicateNames(true),
		jsonv2.WithUnmarshalers(nil),
	)
}
