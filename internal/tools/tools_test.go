package tools

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/qazystack/cozystack-mcp/internal/cozy"
)

// describe_app_kind used to fail the SDK's output validation for every kind with a schema
// ("has type object, want one of null, array"), because the schema was a json.RawMessage.
func TestDescribeAppKindReturnsSchemaObject(t *testing.T) {
	ad := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": cozy.AppDefGVR.GroupVersion().String(),
		"kind":       "ApplicationDefinition",
		"metadata":   map[string]any{"name": "monitoring"},
		"spec": map[string]any{"application": map[string]any{
			"kind": "Monitoring", "plural": "monitorings", "singular": "monitoring",
			"openAPISchema": `{"type":"object","properties":{"logsStorages":{"type":"array","default":[{"name":"generic","storage":"10Gi"}]}}}`,
		}},
	}}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{cozy.AppDefGVR: "ApplicationDefinitionList"}, ad)

	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(s, &Deps{Client: cozy.NewWithDynamic(dyn, "tenant-test")})

	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "describe_app_kind", Arguments: map[string]any{"kind": "Monitoring"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("tool error: %+v", res.Content)
	}
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structured content: %T", res.StructuredContent)
	}
	sch, ok := out["schema"].(map[string]any)
	if !ok || sch["type"] != "object" {
		t.Fatalf("schema not an object: %#v", out["schema"])
	}
}

func TestToolsets(t *testing.T) {
	sets, err := ParseToolsets("apps,inspect")
	if err != nil {
		t.Fatal(err)
	}
	d := &Deps{Toolsets: sets}
	if !d.enabled("get_app") || !d.enabled("inspect_app") || d.enabled("plan_patch_app") || d.enabled("create_backup_job") {
		t.Fatal("toolset filter wrong")
	}
	if _, err := ParseToolsets("apps,root"); err == nil {
		t.Fatal("unknown toolset must fail")
	}
	if all, _ := ParseToolsets("all"); all != nil {
		t.Fatal("all = nil (every toolset)")
	}
	for _, names := range Toolsets {
		for _, n := range names {
			if !(&Deps{}).enabled(n) {
				t.Fatalf("%s must be enabled by default", n)
			}
		}
	}
}
