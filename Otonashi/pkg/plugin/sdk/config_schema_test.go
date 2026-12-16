package sdk_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func float(value float64) *float64 { return &value }

type schemaOnly struct{}

func (schemaOnly) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{Fields: []sdk.ConfigField{{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true}}}
}

func TestConfigSchemaProviderIsOptionalAndAssertable(t *testing.T) {
	var value any = schemaOnly{}
	provider, ok := value.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("schema-only type does not satisfy ConfigSchemaProvider")
	}
	if err := provider.ConfigSchema().Validate(); err != nil {
		t.Fatalf("valid schema rejected: %v", err)
	}
	if _, ok := any(struct{}{}).(sdk.ConfigSchemaProvider); ok {
		t.Fatal("empty type unexpectedly satisfies the optional interface")
	}
}

func TestConfigSchemaValidate(t *testing.T) {
	valid := sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "name", Kind: sdk.ConfigFieldString, Default: ""},
		{Key: "count", Kind: sdk.ConfigFieldInt, Default: 3, Min: float(1), Max: float(10)},
		{Key: "rate", Kind: sdk.ConfigFieldFloat, Default: 0.5, Min: float(0), Max: float(1)},
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true},
		{Key: "items", Kind: sdk.ConfigFieldList, Default: []string{"a"}},
		{Key: "mode", Kind: sdk.ConfigFieldEnum, Default: "a", Enum: []string{"a", "b"}},
		{Key: "token", Kind: sdk.ConfigFieldString, Secret: true},
		{Key: "secret_urls", Kind: sdk.ConfigFieldList, Secret: true},
	}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid schema rejected: %v", err)
	}
	cases := map[string]sdk.ConfigSchema{
		"empty key":      {Fields: []sdk.ConfigField{{Kind: sdk.ConfigFieldString}}},
		"padded key":     {Fields: []sdk.ConfigField{{Key: " x", Kind: sdk.ConfigFieldString}}},
		"unknown kind":   {Fields: []sdk.ConfigField{{Key: "x", Kind: "object"}}},
		"empty enum":     {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldEnum}}},
		"enum default":   {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldEnum, Default: "c", Enum: []string{"a"}}}},
		"secret bool":    {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldBool, Secret: true}}},
		"int fractional": {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldInt, Default: 1.5}}},
		"bad bounds":     {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldInt, Min: float(2), Max: float(1)}}},
		"default below":  {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldInt, Default: 0, Min: float(1)}}},
		"list default":   {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldList, Default: []any{1}}}},
		"string default": {Fields: []sdk.ConfigField{{Key: "x", Kind: sdk.ConfigFieldString, Default: 1}}},
	}
	for name, schema := range cases {
		t.Run(name, func(t *testing.T) {
			if err := schema.Validate(); err == nil {
				t.Fatal("invalid schema accepted")
			}
		})
	}
}

func TestConfigFieldJSONShape(t *testing.T) {
	field := sdk.ConfigField{
		Key: "token", Kind: sdk.ConfigFieldString, Default: "", Title: "Token", Secret: true,
		Min: float(0), Max: float(10),
	}
	encoded, err := json.Marshal(field)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, want := range []string{`"key":"token"`, `"kind":"string"`, `"secret":true`, `"min":0`, `"max":10`} {
		if !strings.Contains(text, want) {
			t.Fatalf("json %s missing %s", text, want)
		}
	}
}
