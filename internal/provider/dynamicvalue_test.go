package provider

import (
	"testing"

	"github.com/reearth/tempura/internal/gen/tfplugin6"
	"github.com/reearth/tempura/internal/logging"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/msgpack"
)

func TestMapToDynamicValueWithSchemaV6_PartialProviderConfig(t *testing.T) {
	p := &GRPCProvider{logger: logging.NewNullLogger()}
	stringType := []byte(`"string"`)

	schema := &tfplugin6.Schema{
		Block: &tfplugin6.Schema_Block{
			Attributes: []*tfplugin6.Schema_Attribute{
				{Name: "client_id", Type: stringType, Optional: true},
				{Name: "client_secret", Type: stringType, Optional: true, Sensitive: true},
				{Name: "public_key", Type: stringType, Optional: true},
			},
			BlockTypes: []*tfplugin6.Schema_NestedBlock{
				{
					TypeName: "assume_role",
					Nesting:  tfplugin6.Schema_NestedBlock_LIST,
					Block: &tfplugin6.Schema_Block{
						Attributes: []*tfplugin6.Schema_Attribute{
							{Name: "role_arn", Type: stringType, Optional: true},
						},
					},
				},
			},
		},
	}

	dv, err := p.mapToDynamicValueWithSchemaV6(map[string]any{
		"client_id":     "mdb_sa_id_example",
		"client_secret": "super-secret",
	}, schema)
	if err != nil {
		t.Fatalf("mapToDynamicValueWithSchemaV6: %v", err)
	}
	if len(dv.Msgpack) == 0 {
		t.Fatal("expected msgpack-encoded config; raw JSON of a partial map is rejected by Atlas as EOF")
	}

	schemaType := schemaBlockToCtyTypeV6(schema.Block)
	got, err := msgpack.Unmarshal(dv.Msgpack, schemaType)
	if err != nil {
		t.Fatalf("msgpack.Unmarshal: %v", err)
	}
	if got.GetAttr("client_id").AsString() != "mdb_sa_id_example" {
		t.Errorf("client_id = %q", got.GetAttr("client_id").AsString())
	}
	if got.GetAttr("client_secret").AsString() != "super-secret" {
		t.Errorf("client_secret mismatch")
	}
	if !got.GetAttr("public_key").IsNull() {
		t.Error("missing optional public_key should be null")
	}
	if !got.GetAttr("assume_role").IsNull() {
		t.Error("missing assume_role block should be null")
	}
}

func TestDynamicValueToStateV6_ListNestedAttribute(t *testing.T) {
	stringType := []byte(`"string"`)
	schema := &tfplugin6.Schema{
		Block: &tfplugin6.Schema_Block{
			Attributes: []*tfplugin6.Schema_Attribute{
				{Name: "id", Type: stringType, Computed: true},
				{Name: "name", Type: stringType, Optional: true},
				{
					Name: "limits",
					NestedType: &tfplugin6.Schema_Object{
						Nesting: tfplugin6.Schema_Object_LIST,
						Attributes: []*tfplugin6.Schema_Attribute{
							{Name: "name", Type: stringType, Computed: true},
							{Name: "value", Type: stringType, Computed: true},
						},
					},
				},
			},
		},
	}

	schemaType := schemaBlockToCtyTypeV6(schema.Block)
	state := cty.ObjectVal(map[string]cty.Value{
		"id":   cty.StringVal("proj-1"),
		"name": cty.StringVal("tempura-prod"),
		"limits": cty.ListVal([]cty.Value{
			cty.ObjectVal(map[string]cty.Value{
				"name":  cty.StringVal("max"),
				"value": cty.StringVal("10"),
			}),
		}),
	})
	packed, err := msgpack.Marshal(state, schemaType)
	if err != nil {
		t.Fatalf("msgpack.Marshal: %v", err)
	}

	got, err := dynamicValueToStateV6("mongodbatlas_project", &tfplugin6.DynamicValue{Msgpack: packed}, schema)
	if err != nil {
		t.Fatalf("dynamicValueToStateV6: %v", err)
	}
	if got == nil || got.ID != "proj-1" {
		t.Fatalf("ID = %v", got)
	}
	if got.Attributes["name"] != "tempura-prod" {
		t.Errorf("name = %v", got.Attributes["name"])
	}
}
