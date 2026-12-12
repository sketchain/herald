package mcp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
)

// outputSchema derives the JSON Schema (draft 2020-12 subset) of a tool's
// structuredContent from its Go type, so the schema and the payload cannot
// drift apart. Rules, mirroring encoding/json:
//   - exported fields use their `json` name; anonymous struct fields are flattened;
//   - a field is required unless its json tag has omitempty;
//   - Timestamp is a date-time string, slices are arrays, pointers are their element;
//   - an `enum:"a,b"` tag restricts a string, a `desc` tag adds a description.
//
// No additionalProperties restriction is emitted: fields may be added later
// without breaking clients (the structuredContent contract is additive).
func outputSchema[T any]() json.RawMessage {
	t := reflect.TypeFor[T]()
	s, err := schemaFor(t)
	if err == nil {
		var b []byte
		if b, err = json.Marshal(s); err == nil {
			return b
		}
	}
	// Only reachable with an unsupported Go type in this package's DTOs,
	// which the schema tests catch.
	slog.Error("cannot derive output schema", "type", t.String(), "error", err)
	return json.RawMessage(`{"type":"object"}`)
}

var timestampType = reflect.TypeFor[Timestamp]()

func schemaFor(t reflect.Type) (map[string]any, error) {
	if t == timestampType {
		return map[string]any{"type": "string", "format": "date-time"}, nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		return schemaFor(t.Elem())
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice, reflect.Array:
		items, err := schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil
	case reflect.Struct:
		props := map[string]any{}
		required := []string{}
		if err := collectFields(t, props, &required); err != nil {
			return nil, err
		}
		return map[string]any{"type": "object", "properties": props, "required": required}, nil
	default:
		return nil, fmt.Errorf("unsupported type %s", t)
	}
}

func collectFields(t reflect.Type, props map[string]any, required *[]string) error {
	for f := range t.Fields() {
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			if err := collectFields(f.Type, props, required); err != nil {
				return err
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		s, err := schemaFor(f.Type)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", t.Name(), f.Name, err)
		}
		if enum := f.Tag.Get("enum"); enum != "" {
			s["enum"] = strings.Split(enum, ",")
		}
		if desc := f.Tag.Get("desc"); desc != "" {
			s["description"] = desc
		}
		props[name] = s
		if !strings.Contains(opts, "omitempty") {
			*required = append(*required, name)
		}
	}
	return nil
}
