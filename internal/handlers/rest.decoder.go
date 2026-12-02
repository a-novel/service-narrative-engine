package handlers

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/google/uuid"
	"github.com/gorilla/schema"

	"github.com/a-novel-kit/golib/httpf"
)

// muxDecoder decodes URL query parameters into the request structs of the endpoints that read their
// input from the query, following their `schema` tags. A repeated parameter fills a slice.
var muxDecoder = newMuxDecoder()

// newMuxDecoder registers the UUID converter, which gorilla/schema needs to fill a slice of UUIDs. A
// malformed UUID yields an invalid value, so the decode fails.
func newMuxDecoder() *schema.Decoder {
	decoder := schema.NewDecoder()
	decoder.RegisterConverter(uuid.UUID{}, func(value string) reflect.Value {
		id, err := uuid.Parse(value)
		if err != nil {
			return reflect.Value{}
		}

		return reflect.ValueOf(id)
	})

	return decoder
}

// decodeClosedJSON decodes the one JSON value of a body into destination, as [httpf.DecodeJSON] does, and
// refuses a member destination does not declare, which that function drops in silence.
//
// The routes that write the plugin registry decode with it. A version is published once, and each later write
// replaces what it names whole. A member the registry does not know yet, dropped in silence, would be lost for
// good, so the write is refused instead.
func decodeClosedJSON(body io.Reader, destination any) error {
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()

	err := decoder.Decode(destination)
	if err != nil {
		return fmt.Errorf("decode JSON request body: %w", err)
	}

	// A body holding nothing past its first value ends in io.EOF.
	err = decoder.Decode(&struct{}{})
	if !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode JSON request body: %w", cmp.Or(err, httpf.ErrJSONMultipleValues))
	}

	return nil
}
