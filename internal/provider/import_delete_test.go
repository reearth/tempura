package provider

import (
	"context"
	"log/slog"
	"testing"

	"github.com/reearth/tempura/internal/gen/tfplugin5"
	"github.com/reearth/tempura/internal/gen/tfplugin6"
	"google.golang.org/grpc"
)

type importDeleteClient5 struct {
	tfplugin5.ProviderClient
	current *tfplugin5.DynamicValue
	applied int
}

func (c *importDeleteClient5) ImportResourceState(context.Context, *tfplugin5.ImportResourceState_Request, ...grpc.CallOption) (*tfplugin5.ImportResourceState_Response, error) {
	return &tfplugin5.ImportResourceState_Response{ImportedResources: []*tfplugin5.ImportResourceState_ImportedResource{{State: &tfplugin5.DynamicValue{Json: []byte(`{"id":"user"}`)}}}}, nil
}

func (c *importDeleteClient5) ReadResource(context.Context, *tfplugin5.ReadResource_Request, ...grpc.CallOption) (*tfplugin5.ReadResource_Response, error) {
	return &tfplugin5.ReadResource_Response{NewState: c.current}, nil
}

func (c *importDeleteClient5) PlanResourceChange(context.Context, *tfplugin5.PlanResourceChange_Request, ...grpc.CallOption) (*tfplugin5.PlanResourceChange_Response, error) {
	return &tfplugin5.PlanResourceChange_Response{}, nil
}

func (c *importDeleteClient5) ApplyResourceChange(context.Context, *tfplugin5.ApplyResourceChange_Request, ...grpc.CallOption) (*tfplugin5.ApplyResourceChange_Response, error) {
	c.applied++
	return &tfplugin5.ApplyResourceChange_Response{}, nil
}

type importDeleteClient6 struct {
	tfplugin6.ProviderClient
	current *tfplugin6.DynamicValue
	applied int
}

func (c *importDeleteClient6) ImportResourceState(context.Context, *tfplugin6.ImportResourceState_Request, ...grpc.CallOption) (*tfplugin6.ImportResourceState_Response, error) {
	return &tfplugin6.ImportResourceState_Response{ImportedResources: []*tfplugin6.ImportResourceState_ImportedResource{{State: &tfplugin6.DynamicValue{Json: []byte(`{"id":"user"}`)}}}}, nil
}

func (c *importDeleteClient6) ReadResource(context.Context, *tfplugin6.ReadResource_Request, ...grpc.CallOption) (*tfplugin6.ReadResource_Response, error) {
	return &tfplugin6.ReadResource_Response{NewState: c.current}, nil
}

func (c *importDeleteClient6) PlanResourceChange(context.Context, *tfplugin6.PlanResourceChange_Request, ...grpc.CallOption) (*tfplugin6.PlanResourceChange_Response, error) {
	return &tfplugin6.PlanResourceChange_Response{}, nil
}

func (c *importDeleteClient6) ApplyResourceChange(context.Context, *tfplugin6.ApplyResourceChange_Request, ...grpc.CallOption) (*tfplugin6.ApplyResourceChange_Response, error) {
	c.applied++
	return &tfplugin6.ApplyResourceChange_Response{}, nil
}

func TestImportAndDeleteSkipsMissingResource(t *testing.T) {
	encodedNull, err := (&GRPCProvider{}).nullDynamicValueWithSchemaV6(&tfplugin6.Schema{Block: &tfplugin6.Schema_Block{}})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		msgpack     []byte
		json        []byte
		wantApplied int
	}{
		{name: "msgpack null", msgpack: encodedNull.Msgpack},
		{name: "JSON null", json: []byte("null")},
		{name: "empty value"},
		{name: "existing msgpack resource", msgpack: []byte{0x80}, wantApplied: 1},
		{name: "existing JSON resource", json: []byte(`{"id":"user"}`), wantApplied: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client5 := &importDeleteClient5{current: &tfplugin5.DynamicValue{Msgpack: tt.msgpack, Json: tt.json}}
			p5 := &GRPCProvider{grpcClient5: client5, logger: slog.New(slog.DiscardHandler), resourceMetaJson5: map[string]*tfplugin5.Schema{"example_user": {}}}
			if err := p5.importAndDeleteResourceV5(t.Context(), "example_user", "user"); err != nil {
				t.Fatalf("protocol 5: %v", err)
			}
			if client5.applied != tt.wantApplied {
				t.Errorf("protocol 5 applied %d changes, want %d", client5.applied, tt.wantApplied)
			}

			client6 := &importDeleteClient6{current: &tfplugin6.DynamicValue{Msgpack: tt.msgpack, Json: tt.json}}
			p6 := &GRPCProvider{grpcClient6: client6, logger: slog.New(slog.DiscardHandler), resourceMetaJson6: map[string]*tfplugin6.Schema{"example_user": {}}}
			if err := p6.importAndDeleteResourceV6(t.Context(), "example_user", "user"); err != nil {
				t.Fatalf("protocol 6: %v", err)
			}
			if client6.applied != tt.wantApplied {
				t.Errorf("protocol 6 applied %d changes, want %d", client6.applied, tt.wantApplied)
			}
		})
	}
}
