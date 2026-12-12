package router

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// validateSchema checks a decoded JSON value against the JSON Schema subset
// used by the tools' outputSchema (type, properties, required, items, enum,
// format date-time). It returns every violation found.
func validateSchema(schema map[string]any, v any, path string) []string {
	var errs []string
	fail := func(format string, args ...any) {
		errs = append(errs, path+": "+fmt.Sprintf(format, args...))
	}
	if path == "" {
		path = "$"
	}

	typ, _ := schema["type"].(string)
	switch typ {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			fail("want object, got %T", v)
			return errs
		}
		props, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, r := range required {
			name, _ := r.(string)
			if _, ok := obj[name]; !ok {
				fail("missing required property %q", name)
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sub, ok := props[k].(map[string]any)
			if !ok {
				fail("property %q not declared in the schema", k)
				continue
			}
			errs = append(errs, validateSchema(sub, obj[k], path+"."+k)...)
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			fail("want array, got %T", v)
			return errs
		}
		items, _ := schema["items"].(map[string]any)
		for i, item := range arr {
			errs = append(errs, validateSchema(items, item, fmt.Sprintf("%s[%d]", path, i))...)
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			fail("want string, got %T", v)
			return errs
		}
		if schema["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, str); err != nil {
				fail("not an RFC 3339 date-time: %q", str)
			}
		}
		if enum, ok := schema["enum"].([]any); ok && !slices.Contains(enum, any(str)) {
			fail("%q not in enum %v", str, enum)
		}
	case "integer":
		n, ok := v.(float64)
		if !ok || n != float64(int64(n)) {
			fail("want integer, got %v", v)
		}
	case "number":
		if _, ok := v.(float64); !ok {
			fail("want number, got %T", v)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			fail("want boolean, got %T", v)
		}
	default:
		fail("schema without a supported type: %v", schema)
	}
	return errs
}

// errorSchema is the shape of structuredContent on failed calls.
var errorSchema = map[string]any{
	"type":     "object",
	"required": []any{"code", "message"},
	"properties": map[string]any{
		"code":    map[string]any{"type": "string", "enum": []any{"forbidden", "not_found", "invalid_argument", "conflict", "internal"}},
		"message": map[string]any{"type": "string"},
	},
}
