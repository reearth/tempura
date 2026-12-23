package provider

import (
	"reflect"
	"testing"

	"github.com/reearth/tempura/internal/gen/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

func TestGoToCtyValue_String(t *testing.T) {
	val, err := goToCtyValue("hello", cty.String)
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.AsString() != "hello" {
		t.Errorf("got %q, want hello", val.AsString())
	}
}

func TestGoToCtyValue_StringFromOther(t *testing.T) {
	val, err := goToCtyValue(123, cty.String)
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.AsString() != "123" {
		t.Errorf("got %q, want 123", val.AsString())
	}
}

func TestGoToCtyValue_Number(t *testing.T) {
	tests := []struct {
		name  string
		input any
		want  float64
	}{
		{"int", 42, 42},
		{"int64", int64(100), 100},
		{"float64", 3.14, 3.14},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			val, err := goToCtyValue(tt.input, cty.Number)
			if err != nil {
				t.Fatalf("goToCtyValue() error = %v", err)
			}
			f, _ := val.AsBigFloat().Float64()
			if f != tt.want {
				t.Errorf("got %v, want %v", f, tt.want)
			}
		})
	}
}

func TestGoToCtyValue_NumberError(t *testing.T) {
	_, err := goToCtyValue("not a number", cty.Number)
	if err == nil {
		t.Error("expected error for invalid number conversion")
	}
}

func TestGoToCtyValue_Bool(t *testing.T) {
	val, err := goToCtyValue(true, cty.Bool)
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if !val.True() {
		t.Error("expected true")
	}
}

func TestGoToCtyValue_BoolError(t *testing.T) {
	_, err := goToCtyValue("not a bool", cty.Bool)
	if err == nil {
		t.Error("expected error for invalid bool conversion")
	}
}

func TestGoToCtyValue_Nil(t *testing.T) {
	val, err := goToCtyValue(nil, cty.String)
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if !val.IsNull() {
		t.Error("expected null value")
	}
}

func TestGoToCtyValue_List(t *testing.T) {
	input := []any{"a", "b", "c"}
	val, err := goToCtyValue(input, cty.List(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.LengthInt() != 3 {
		t.Errorf("list length = %d, want 3", val.LengthInt())
	}
}

func TestGoToCtyValue_ListEmpty(t *testing.T) {
	input := []any{}
	val, err := goToCtyValue(input, cty.List(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.LengthInt() != 0 {
		t.Errorf("list length = %d, want 0", val.LengthInt())
	}
}

func TestGoToCtyValue_ListNonSlice(t *testing.T) {
	val, err := goToCtyValue("not a slice", cty.List(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if !val.IsNull() {
		t.Error("expected null for non-slice input")
	}
}

func TestGoToCtyValue_Set(t *testing.T) {
	input := []any{"a", "b"}
	val, err := goToCtyValue(input, cty.Set(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.LengthInt() != 2 {
		t.Errorf("set length = %d, want 2", val.LengthInt())
	}
}

func TestGoToCtyValue_Map(t *testing.T) {
	input := map[string]any{"key1": "val1", "key2": "val2"}
	val, err := goToCtyValue(input, cty.Map(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.LengthInt() != 2 {
		t.Errorf("map length = %d, want 2", val.LengthInt())
	}
}

func TestGoToCtyValue_MapEmpty(t *testing.T) {
	input := map[string]any{}
	val, err := goToCtyValue(input, cty.Map(cty.String))
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.LengthInt() != 0 {
		t.Errorf("map length = %d, want 0", val.LengthInt())
	}
}

func TestGoToCtyValue_Object(t *testing.T) {
	input := map[string]any{"name": "test", "count": int64(5)}
	objType := cty.Object(map[string]cty.Type{
		"name":  cty.String,
		"count": cty.Number,
	})
	val, err := goToCtyValue(input, objType)
	if err != nil {
		t.Fatalf("goToCtyValue() error = %v", err)
	}
	if val.GetAttr("name").AsString() != "test" {
		t.Error("name attribute mismatch")
	}
}

func TestGoToCtyValueDynamic(t *testing.T) {
	tests := []struct {
		name  string
		input any
	}{
		{"string", "hello"},
		{"bool", true},
		{"int", 42},
		{"int64", int64(100)},
		{"float64", 3.14},
		{"nil", nil},
		{"empty slice", []any{}},
		{"slice", []any{"a", "b"}},
		{"empty map", map[string]any{}},
		{"map", map[string]any{"key": "value"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := goToCtyValueDynamic(tt.input)
			if err != nil {
				t.Errorf("goToCtyValueDynamic() error = %v", err)
			}
		})
	}
}

func TestGoToCtyValueDynamic_UnsupportedType(t *testing.T) {
	_, err := goToCtyValueDynamic(struct{}{})
	if err == nil {
		t.Error("expected error for unsupported type")
	}
}

func TestMapToCtyValue(t *testing.T) {
	schemaType := cty.Object(map[string]cty.Type{
		"name":    cty.String,
		"enabled": cty.Bool,
	})

	input := map[string]any{
		"name":    "test",
		"enabled": true,
	}

	val, err := mapToCtyValue(input, schemaType)
	if err != nil {
		t.Fatalf("mapToCtyValue() error = %v", err)
	}

	if val.GetAttr("name").AsString() != "test" {
		t.Error("name mismatch")
	}
	if !val.GetAttr("enabled").True() {
		t.Error("enabled should be true")
	}
}

func TestMapToCtyValue_MissingAttribute(t *testing.T) {
	schemaType := cty.Object(map[string]cty.Type{
		"name":     cty.String,
		"optional": cty.String,
	})

	input := map[string]any{
		"name": "test",
	}

	val, err := mapToCtyValue(input, schemaType)
	if err != nil {
		t.Fatalf("mapToCtyValue() error = %v", err)
	}

	if val.GetAttr("optional").IsNull() != true {
		t.Error("missing attribute should be null")
	}
}

func TestMapToCtyValue_NonObject(t *testing.T) {
	_, err := mapToCtyValue(map[string]any{}, cty.String)
	if err == nil {
		t.Error("expected error for non-object schema type")
	}
}

func TestCtyValueToMap(t *testing.T) {
	input := cty.ObjectVal(map[string]cty.Value{
		"name":  cty.StringVal("test"),
		"count": cty.NumberIntVal(42),
	})

	result := ctyValueToMap(input)
	if result == nil {
		t.Fatal("result should not be nil")
	}
	if result["name"] != "test" {
		t.Errorf("name = %v, want test", result["name"])
	}
	if result["count"] != int64(42) {
		t.Errorf("count = %v, want 42", result["count"])
	}
}

func TestCtyValueToMap_Null(t *testing.T) {
	result := ctyValueToMap(cty.NullVal(cty.EmptyObject))
	if result != nil {
		t.Error("null value should return nil")
	}
}

func TestCtyValueToMap_NonObject(t *testing.T) {
	result := ctyValueToMap(cty.StringVal("not an object"))
	if result != nil {
		t.Error("non-object should return nil")
	}
}

func TestCtyValueToGo(t *testing.T) {
	tests := []struct {
		name   string
		input  cty.Value
		want   any
		wantOk bool
	}{
		{
			name:   "string",
			input:  cty.StringVal("hello"),
			want:   "hello",
			wantOk: true,
		},
		{
			name:   "number int",
			input:  cty.NumberIntVal(42),
			want:   int64(42),
			wantOk: true,
		},
		{
			name:   "number float",
			input:  cty.NumberFloatVal(3.14),
			want:   3.14,
			wantOk: true,
		},
		{
			name:   "bool",
			input:  cty.BoolVal(true),
			want:   true,
			wantOk: true,
		},
		{
			name:   "null",
			input:  cty.NullVal(cty.String),
			want:   nil,
			wantOk: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ctyValueToGo(tt.input)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ctyValueToGo() = %v (%T), want %v (%T)", got, got, tt.want, tt.want)
			}
		})
	}
}

func TestCtyValueToGo_List(t *testing.T) {
	input := cty.ListVal([]cty.Value{
		cty.StringVal("a"),
		cty.StringVal("b"),
	})

	result := ctyValueToGo(input)
	slice, ok := result.([]any)
	if !ok {
		t.Fatal("expected slice")
	}
	if len(slice) != 2 {
		t.Errorf("slice length = %d, want 2", len(slice))
	}
}

func TestCtyValueToGo_Map(t *testing.T) {
	input := cty.MapVal(map[string]cty.Value{
		"key1": cty.StringVal("val1"),
		"key2": cty.StringVal("val2"),
	})

	result := ctyValueToGo(input)
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatal("expected map")
	}
	if len(m) != 2 {
		t.Errorf("map length = %d, want 2", len(m))
	}
}

func TestSchemaAttrTypeToCtyV5_Empty(t *testing.T) {
	result := schemaAttrTypeToCtyV5(nil)
	if result != cty.DynamicPseudoType {
		t.Error("empty bytes should return DynamicPseudoType")
	}
}

func TestSchemaAttrTypeToCtyV5_InvalidJSON(t *testing.T) {
	result := schemaAttrTypeToCtyV5([]byte("invalid"))
	if result != cty.DynamicPseudoType {
		t.Error("invalid JSON should return DynamicPseudoType")
	}
}

func TestSchemaAttrTypeToCtyV5_String(t *testing.T) {
	result := schemaAttrTypeToCtyV5([]byte(`"string"`))
	if result != cty.String {
		t.Errorf("got %v, want cty.String", result)
	}
}

func TestSchemaAttrTypeToCtyV6_Empty(t *testing.T) {
	result := schemaAttrTypeToCtyV6(nil)
	if result != cty.DynamicPseudoType {
		t.Error("empty bytes should return DynamicPseudoType")
	}
}

func TestSchemaBlockToCtyTypeV5_Nil(t *testing.T) {
	result := schemaBlockToCtyTypeV5(nil)
	if !result.Equals(cty.EmptyObject) {
		t.Error("nil block should return EmptyObject")
	}
}

func TestSchemaBlockToCtyTypeV6_Nil(t *testing.T) {
	result := schemaBlockToCtyTypeV6(nil)
	if !result.Equals(cty.EmptyObject) {
		t.Error("nil block should return EmptyObject")
	}
}

func TestSchemaBlockToCtyTypeV6_NestedType(t *testing.T) {
	stringType := []byte(`"string"`)
	got := schemaBlockToCtyTypeV6(&tfplugin6.Schema_Block{
		Attributes: []*tfplugin6.Schema_Attribute{
			{Name: "name", Type: stringType},
			{
				Name: "limits",
				NestedType: &tfplugin6.Schema_Object{
					Nesting: tfplugin6.Schema_Object_LIST,
					Attributes: []*tfplugin6.Schema_Attribute{
						{Name: "value", Type: stringType},
					},
				},
			},
		},
	})
	limits := got.AttributeTypes()["limits"]
	if !limits.IsListType() || !limits.ElementType().IsObjectType() {
		t.Fatalf("limits type = %s, want list of object", limits.FriendlyName())
	}
}
