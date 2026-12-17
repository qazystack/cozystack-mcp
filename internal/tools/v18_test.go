package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/qazystack/cozystack-mcp/internal/cozy"
	"github.com/qazystack/cozystack-mcp/internal/guard"
	"github.com/qazystack/cozystack-mcp/internal/plan"
)

// v18 returns Deps on a fake cluster that serves the ApplicationDefinitions of Cozystack v1.8.0 (testdata, kinds and schemas
// only) plus the given objects.
func v18(t *testing.T, objs ...runtime.Object) *Deps {
	t.Helper()
	raw, err := os.ReadFile("testdata/appdefs-v1.8.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var list unstructured.UnstructuredList
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	kinds := map[schema.GroupVersionResource]string{cozy.AppDefGVR: "ApplicationDefinitionList"}
	for i := range list.Items {
		objs = append(objs, &list.Items[i])
		plural, _, _ := unstructured.NestedString(list.Items[i].Object, "spec", "application", "plural")
		kind, _, _ := unstructured.NestedString(list.Items[i].Object, "spec", "application", "kind")
		kinds[cozy.AppsGroupVersion.WithResource(plural)] = kind + "List"
	}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), kinds, objs...)
	return &Deps{Client: cozy.NewWithDynamic(dyn, "tenant-test"), Tokens: plan.NewTokens(time.Minute)}
}

func app(kind, name string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": cozy.AppsGroupVersion.String(), "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": "tenant-test", "resourceVersion": "7"}, "spec": spec,
	}}
}

func finding(p PlanOut, rule string) *guard.Finding {
	for i := range p.Findings {
		if p.Findings[i].Rule == rule {
			return &p.Findings[i]
		}
	}
	return nil
}

// Every kind of v1.8.0 must be understood: its schema parses, and an empty spec has no unknown fields.
func TestEveryV18KindPlans(t *testing.T) {
	d := v18(t)
	ctx := context.Background()
	kinds, err := d.Client.Kinds(ctx, false)
	if err != nil || len(kinds) < 25 {
		t.Fatalf("kinds: %d %v", len(kinds), err)
	}
	for _, k := range kinds {
		p := planCreate(ctx, d, CreateIn{AppIn: AppIn{Kind: k.Kind, Name: "x"}, Spec: map[string]any{}})
		if p.Error != "" {
			t.Errorf("%s: %s", k.Kind, p.Error)
		}
		for _, f := range p.Findings {
			if strings.Contains(f.Message, "could not be checked") || f.Rule == "unknown-field" {
				t.Errorf("%s: %s: %s", k.Kind, f.Rule, f.Message)
			}
		}
	}
	for _, want := range []string{"KubernetesNodes", "Valkey", "VirtualPrivateCloud", "ComputePlane"} {
		if _, err := d.Client.ResolveKind(ctx, want, false); err != nil {
			t.Errorf("kind %s of v1.8: %v", want, err)
		}
	}
}

func TestThrowawayRedisPlan(t *testing.T) {
	d := v18(t)
	p := planCreate(context.Background(), d, CreateIn{AppIn: AppIn{Kind: "redis", Name: "mcp-smoke"},
		Spec: map[string]any{"replicas": 1, "size": "1Gi", "storageClass": "replicated", "resourcesPreset": "nano"}})
	if p.Blocked || p.ConfirmationToken == "" || p.Kind != "Redis" || p.Namespace != "tenant-test" {
		t.Fatalf("plan: %+v", p)
	}
	if f := finding(p, "replicated-volume-alerts"); f == nil || f.Severity != guard.Info {
		t.Fatalf("want the DRBD note, got %+v", p.Findings)
	}
	if p.WritesEnabled {
		t.Fatal("writes are off by default")
	}
}

// Worker pools left the Kubernetes kind: a v1.6-style spec must not pass silently.
func TestKubernetesNodeGroupsAreUnknownOnV18(t *testing.T) {
	d := v18(t)
	p := planCreate(context.Background(), d, CreateIn{AppIn: AppIn{Kind: "Kubernetes", Name: "dev"},
		Spec: map[string]any{"storageClass": "replicated", "nodeGroups": map[string]any{"md0": map[string]any{"minReplicas": 1}}, "talos": map[string]any{"version": "v1.13.12"}}})
	f := finding(p, "unknown-field")
	if f == nil || !strings.Contains(f.Message, "nodeGroups") || !strings.Contains(f.Message, "KubernetesNodes") {
		t.Fatalf("want an unknown-field warning that points at KubernetesNodes, got %+v", p.Findings)
	}
}

func TestKubernetesNodesPoolOnV18(t *testing.T) {
	pool := app("KubernetesNodes", "dev-md0", map[string]any{"cluster": "dev", "storageClass": "replicated", "instanceType": "u1.large", "minReplicas": int64(1), "maxReplicas": int64(3)})
	d := v18(t, pool)
	ctx := context.Background()

	ok := planCreate(ctx, d, CreateIn{AppIn: AppIn{Kind: "KubernetesNodes", Name: "dev-gpu"}, Spec: map[string]any{
		"cluster": "dev", "storageClass": "replicated", "talos": map[string]any{"sysctls": map[string]any{"user.max_user_namespaces": "11255"}}}})
	if ok.Blocked || finding(ok, "kubernetes-nodes-sysctls") == nil || finding(ok, "unknown-field") != nil {
		t.Fatalf("a pool with talos.sysctls is valid on v1.8: %+v", ok)
	}

	moved := planPatch(ctx, d, PatchIn{AppIn: AppIn{Kind: "KubernetesNodes", Name: "dev-md0"}, Patch: map[string]any{"cluster": "prod"}})
	if !moved.Blocked || finding(moved, "immutable-field") == nil || moved.ConfirmationToken != "" {
		t.Fatalf("cluster is immutable in the v1.8 schema: %+v", moved)
	}
	class := planPatch(ctx, d, PatchIn{AppIn: AppIn{Kind: "KubernetesNodes", Name: "dev-md0"}, Patch: map[string]any{"storageClass": "local"}})
	if !class.Blocked || finding(class, "storage-class-immutable") == nil || finding(class, "immutable-field") != nil {
		t.Fatalf("storageClass change: one block, not two: %+v", class.Findings)
	}
	scale := planPatch(ctx, d, PatchIn{AppIn: AppIn{Kind: "KubernetesNodes", Name: "dev-md0"}, Patch: map[string]any{"minReplicas": 2}})
	if scale.Blocked || len(scale.Changes) != 1 || scale.ResourceVersion != "7" || finding(scale, "kubernetes-nodes-roll") != nil {
		t.Fatalf("scaling a pool: %+v", scale)
	}
	typo := planPatch(ctx, d, PatchIn{AppIn: AppIn{Kind: "KubernetesNodes", Name: "dev-md0"}, Patch: map[string]any{"talos": map[string]any{"sysctl": map[string]any{"a": "1"}}}})
	if f := finding(typo, "unknown-field"); f == nil || !strings.Contains(f.Message, "talos.sysctl") {
		t.Fatalf("a misspelt field must be reported: %+v", typo.Findings)
	}
}

func TestClickHouse258AndOpenBAOStaticSealOnV18(t *testing.T) {
	d := v18(t)
	ctx := context.Background()
	ch := planCreate(ctx, d, CreateIn{AppIn: AppIn{Kind: "ClickHouse", Name: "c"}, Spec: map[string]any{"version": "v25.8", "storageClass": "replicated"}})
	if ch.Blocked || finding(ch, "clickhouse-version") != nil {
		t.Fatalf("ClickHouse v25.8 exists on v1.8: %+v", ch.Findings)
	}
	bad := planCreate(ctx, d, CreateIn{AppIn: AppIn{Kind: "ClickHouse", Name: "c"}, Spec: map[string]any{"version": "v26.1", "storageClass": "replicated"}})
	if !bad.Blocked || finding(bad, "schema") == nil {
		t.Fatalf("an unknown ClickHouse version must fail the schema: %+v", bad.Findings)
	}
	bao := planCreate(ctx, d, CreateIn{AppIn: AppIn{Kind: "OpenBAO", Name: "b"}, Spec: map[string]any{"storageClass": "replicated",
		"seal": map[string]any{"type": "static", "secretName": "bao-unseal", "keyId": "k1"}}})
	if bao.Blocked || finding(bao, "openbao-static-seal") == nil || finding(bao, "unknown-field") != nil {
		t.Fatalf("OpenBAO static seal: %+v", bao.Findings)
	}
}

// The registered tools without --allow-writes: no write tool, and cluster_info answers.
func TestReadOnlyToolListAndClusterInfo(t *testing.T) {
	d := v18(t)
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(s, d)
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
	lt, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range lt.Tools {
		names[tool.Name] = true
	}
	for _, w := range Toolsets["write"] {
		if names[w] {
			t.Fatalf("%s must not exist without --allow-writes", w)
		}
	}
	if names["create_backup_job"] || !names["cluster_info"] || !names["plan_create_app"] {
		t.Fatalf("tool list: %v", names)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "cluster_info", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("cluster_info: %v %+v", err, res)
	}
	out, _ := res.StructuredContent.(map[string]any)
	if out["writesEnabled"] != false || out["appKinds"].(float64) < 25 || out["defaultNamespace"] != "tenant-test" {
		t.Fatalf("cluster_info: %#v", out)
	}
}
