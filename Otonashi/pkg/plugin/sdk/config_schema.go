package sdk

import (
	"fmt"
	"math"
	"strings"
)

// Plugin-declared configuration metadata.
//
// A plugin that wants its operator-facing settings rendered and validated by
// the built-in control plane implements ConfigSchemaProvider in addition to
// Plugin. The interface is optional and separate from Plugin on purpose: it
// follows the ADR 0011/0012 extension style, so existing plugins and plugin
// test doubles keep compiling without a new method.
//
// The schema is metadata only. It never carries real values, and the core does
// not use it for dispatch, permissions, or ConfigView resolution. A plugin that
// does not implement the interface simply cannot have its settings edited
// through the control plane; it still runs normally.

// ConfigFieldKind names the value shape of one plugin setting. The values map
// to JSON shapes stored in plugins.settings, not to Go types.
type ConfigFieldKind string

const (
	// ConfigFieldString is a JSON string.
	ConfigFieldString ConfigFieldKind = "string"
	// ConfigFieldInt is a JSON number with an integral value.
	ConfigFieldInt ConfigFieldKind = "int"
	// ConfigFieldFloat is a JSON number, including fractions.
	ConfigFieldFloat ConfigFieldKind = "float"
	// ConfigFieldBool is a JSON boolean.
	ConfigFieldBool ConfigFieldKind = "bool"
	// ConfigFieldList is a JSON array of strings. Layering replaces the whole
	// field; it never appends or merges array items.
	ConfigFieldList ConfigFieldKind = "list"
	// ConfigFieldEnum is a JSON string constrained to Enum.
	ConfigFieldEnum ConfigFieldKind = "enum"
)

// ConfigField describes one setting key inside a plugin's settings block.
//
// Default is the documented fallback the plugin uses when the key is absent.
// It must match Kind (string for string/enum, bool for bool, a number for
// int/float, []string for list). Min and Max are optional inclusive bounds for
// int/float. Enum lists the accepted values for ConfigFieldEnum.
//
// Secret marks a credential-like value. It is valid for string, enum and list
// fields. The control plane masks a non-empty value on read and keeps the
// stored value when a write sends "***" or an empty value ("" or []), so a
// round-tripped form can never overwrite a real token, path or URL with a mask.
type ConfigField struct {
	Key         string          `json:"key"`
	Kind        ConfigFieldKind `json:"kind"`
	Default     any             `json:"default,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Secret      bool            `json:"secret,omitempty"`
}

// ConfigSchema is the complete, ordered field list for one plugin's settings.
// Order is presentation order; it has no behavioural meaning.
type ConfigSchema struct {
	Description string        `json:"description,omitempty"`
	Fields      []ConfigField `json:"fields"`
}

// ConfigSchemaProvider is the optional extension a plugin implements to expose
// its settings metadata. ConfigSchema must be pure and cheap: the core may call
// it on every control-plane request, and it must never perform I/O or read the
// current ConfigView.
type ConfigSchemaProvider interface {
	ConfigSchema() ConfigSchema
}

// Validate checks the declaration itself, not a concrete settings value:
// non-empty unique keys, known kinds, enum values, bounds and defaults that
// match their declared kind. The control plane rejects a malformed schema
// instead of exposing an ambiguous form.
func (s ConfigSchema) Validate() error {
	seen := make(map[string]struct{}, len(s.Fields))
	for _, field := range s.Fields {
		key := strings.TrimSpace(field.Key)
		if key == "" {
			return fmt.Errorf("configuration schema contains an empty key")
		}
		if key != field.Key {
			return fmt.Errorf("configuration schema key %q has surrounding whitespace", field.Key)
		}
		if _, exists := seen[key]; exists {
			return fmt.Errorf("configuration schema contains duplicate key %q", key)
		}
		seen[key] = struct{}{}
		switch field.Kind {
		case ConfigFieldString, ConfigFieldInt, ConfigFieldFloat, ConfigFieldBool, ConfigFieldList, ConfigFieldEnum:
		default:
			return fmt.Errorf("configuration schema key %q has unknown type %q", key, field.Kind)
		}
		if field.Kind == ConfigFieldEnum && len(field.Enum) == 0 {
			return fmt.Errorf("configuration schema enum %q has no values", key)
		}
		if field.Secret && field.Kind != ConfigFieldString && field.Kind != ConfigFieldEnum && field.Kind != ConfigFieldList {
			return fmt.Errorf("configuration schema key %q marks a non-string/list value as secret", key)
		}
		if field.Min != nil && field.Max != nil && *field.Min > *field.Max {
			return fmt.Errorf("configuration schema key %q has min greater than max", key)
		}
		if field.Default == nil {
			continue
		}
		number, isNumber, err := defaultNumber(field)
		if err != nil {
			return err
		}
		if isNumber {
			if field.Min != nil && number < *field.Min {
				return fmt.Errorf("configuration schema key %q has a default below min", key)
			}
			if field.Max != nil && number > *field.Max {
				return fmt.Errorf("configuration schema key %q has a default above max", key)
			}
		}
	}
	return nil
}

// defaultNumber validates a numeric field's default and returns its value. For
// non-numeric fields isNumber is false and err reports a type mismatch.
func defaultNumber(field ConfigField) (number float64, isNumber bool, err error) {
	value := field.Default
	switch field.Kind {
	case ConfigFieldString:
		if _, ok := value.(string); !ok {
			return 0, false, fmt.Errorf("configuration schema key %q has a non-string default", field.Key)
		}
	case ConfigFieldEnum:
		text, ok := value.(string)
		if !ok {
			return 0, false, fmt.Errorf("configuration schema key %q has a non-string default", field.Key)
		}
		for _, allowed := range field.Enum {
			if text == allowed {
				return 0, false, nil
			}
		}
		return 0, false, fmt.Errorf("configuration schema key %q has a default outside its enum", field.Key)
	case ConfigFieldBool:
		if _, ok := value.(bool); !ok {
			return 0, false, fmt.Errorf("configuration schema key %q has a non-boolean default", field.Key)
		}
	case ConfigFieldList:
		switch typed := value.(type) {
		case []string:
			return 0, false, nil
		case []any:
			for _, item := range typed {
				if _, ok := item.(string); !ok {
					return 0, false, fmt.Errorf("configuration schema key %q has a non-string list default", field.Key)
				}
			}
		default:
			return 0, false, fmt.Errorf("configuration schema key %q has a non-list default", field.Key)
		}
	case ConfigFieldInt, ConfigFieldFloat:
		candidate, ok := numeric(value)
		if !ok || math.IsNaN(candidate) || math.IsInf(candidate, 0) {
			return 0, false, fmt.Errorf("configuration schema key %q has a non-numeric default", field.Key)
		}
		if field.Kind == ConfigFieldInt && candidate != math.Trunc(candidate) {
			return 0, false, fmt.Errorf("configuration schema key %q has a non-integer default", field.Key)
		}
		return candidate, true, nil
	}
	return 0, false, nil
}

func numeric(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int8:
		return float64(typed), true
	case int16:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint8:
		return float64(typed), true
	case uint16:
		return float64(typed), true
	case uint32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	default:
		return 0, false
	}
}
