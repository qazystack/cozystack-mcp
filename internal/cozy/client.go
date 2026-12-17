// Package cozy talks to the Cozystack aggregated API (apps.cozystack.io) and to the ApplicationDefinitions that describe it.
// It uses the caller's own credentials (kubeconfig or in-cluster token): the server has no privileges of its own.
package cozy

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	// AppDefGVR is the cluster-scoped catalogue of application kinds.
	AppDefGVR = schema.GroupVersionResource{Group: "cozystack.io", Version: "v1alpha1", Resource: "applicationdefinitions"}
	// AppsGroupVersion serves the applications themselves.
	AppsGroupVersion = schema.GroupVersion{Group: "apps.cozystack.io", Version: "v1alpha1"}
	eventsGVR        = schema.GroupVersionResource{Version: "v1", Resource: "events"}
)

// Kind is one application kind from an ApplicationDefinition.
type Kind struct {
	Name     string          `json:"name"`     // ApplicationDefinition name, e.g. "postgres"
	Kind     string          `json:"kind"`     // e.g. "Postgres"
	Plural   string          `json:"plural"`   // e.g. "postgreses"
	Singular string          `json:"singular"` // e.g. "postgres"
	Schema   json.RawMessage `json:"schema,omitempty"`
}

// Client wraps a dynamic client with the caller's identity.
type Client struct {
	dyn       dynamic.Interface
	kube      kubernetes.Interface // pods and logs; nil in tests that only need the dynamic client
	Namespace string               // default namespace (the tenant's), may be empty
	id        Identity
}

// Options select the cluster and the identity of one server instance. One instance talks to exactly one cluster:
// run one instance per cluster (each with its own --kubeconfig/--context and --cluster-name).
type Options struct {
	Kubeconfig  string   // path; "" = KUBECONFIG / ~/.kube/config / in-cluster
	Context     string   // kubeconfig context; "" = current-context
	Namespace   string   // default tenant namespace; "" = the context's
	ClusterName string   // label shown in plans and errors; "" = the kubeconfig cluster name
	As          string   // impersonate this user (the kubeconfig identity needs the impersonate right)
	AsGroups    []string // impersonated groups
}

// New builds a client for one cluster and identity.
func New(o Options) (*Client, error) {
	cfg, ns, id, err := restConfig(o.Kubeconfig, o.Context)
	if err != nil {
		return nil, err
	}
	if len(o.AsGroups) > 0 && o.As == "" {
		return nil, fmt.Errorf("--as-group needs --as (Kubernetes impersonates groups only together with a user name)")
	}
	if o.As != "" {
		cfg.Impersonate = rest.ImpersonationConfig{UserName: o.As, Groups: o.AsGroups}
		id.As, id.AsGroups = o.As, o.AsGroups
	}
	id.ClusterName = o.ClusterName
	if o.Namespace == "" {
		o.Namespace = ns
	}
	return fromConfig(cfg, o.Namespace, id)
}

func fromConfig(cfg *rest.Config, namespace string, id Identity) (*Client, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = requestTimeout
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{dyn: dyn, kube: kube, Namespace: namespace, id: id}, nil
}

// requestTimeout bounds every API call, so an unreachable cluster gives an explained error instead of a hung tool.
const requestTimeout = 30 * time.Second

// NewWithClients is used by tests that also need pods and logs.
func NewWithClients(dyn dynamic.Interface, kube kubernetes.Interface, namespace string) *Client {
	return &Client{dyn: dyn, kube: kube, Namespace: namespace}
}

// NewWithDynamic is used by tests.
func NewWithDynamic(dyn dynamic.Interface, namespace string) *Client {
	return &Client{dyn: dyn, Namespace: namespace}
}

func restConfig(kubeconfig, context string) (*rest.Config, string, Identity, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = kubeconfig
	}
	id := Identity{Kubeconfig: strings.Join(rules.GetLoadingPrecedence(), ":")}
	if kubeconfig != "" {
		id.Kubeconfig = kubeconfig
	}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: context})
	cfg, err := cc.ClientConfig()
	if err != nil {
		if ic, ierr := rest.InClusterConfig(); ierr == nil && kubeconfig == "" && context == "" {
			ic.UserAgent = "cozystack-mcp"
			return ic, "", Identity{Kubeconfig: "in-cluster", Server: ic.Host, Auth: "service account token"}, nil
		}
		hint := "check --kubeconfig and --context"
		if raw, rerr := cc.RawConfig(); rerr == nil && len(raw.Contexts) > 0 {
			names := make([]string, 0, len(raw.Contexts))
			for n := range raw.Contexts {
				names = append(names, n)
			}
			sort.Strings(names)
			hint = "contexts in this kubeconfig: " + strings.Join(names, ", ")
		}
		return nil, "", id, fmt.Errorf("kubeconfig %s, context %q: %w (%s)", id.Kubeconfig, context, err, hint)
	}
	if raw, rerr := cc.RawConfig(); rerr == nil {
		id.Context = raw.CurrentContext
		if context != "" {
			id.Context = context
		}
		if ctx := raw.Contexts[id.Context]; ctx != nil {
			id.Cluster, id.User = ctx.Cluster, ctx.AuthInfo
			id.Auth, id.ExecCommand = describeAuth(raw.AuthInfos[ctx.AuthInfo])
		}
	}
	id.Server = cfg.Host
	ns, _, _ := cc.Namespace()
	cfg.UserAgent = "cozystack-mcp"
	return cfg, ns, id, nil
}

// Kinds lists application kinds, sorted by kind.
func (c *Client) Kinds(ctx context.Context, withSchema bool) ([]Kind, error) {
	list, err := c.dyn.Resource(AppDefGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]Kind, 0, len(list.Items))
	for _, it := range list.Items {
		k := Kind{Name: it.GetName()}
		k.Kind, _, _ = unstructured.NestedString(it.Object, "spec", "application", "kind")
		k.Plural, _, _ = unstructured.NestedString(it.Object, "spec", "application", "plural")
		k.Singular, _, _ = unstructured.NestedString(it.Object, "spec", "application", "singular")
		if withSchema {
			s, _, _ := unstructured.NestedString(it.Object, "spec", "application", "openAPISchema")
			if json.Valid([]byte(s)) {
				k.Schema = json.RawMessage(s)
			}
		}
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out, nil
}

// ResolveKind accepts a kind ("Postgres"), a plural or a singular, case-insensitive.
func (c *Client) ResolveKind(ctx context.Context, name string, withSchema bool) (Kind, error) {
	kinds, err := c.Kinds(ctx, withSchema)
	if err != nil {
		return Kind{}, err
	}
	n := strings.ToLower(name)
	for _, k := range kinds {
		if strings.ToLower(k.Kind) == n || k.Plural == n || k.Singular == n || k.Name == n {
			return k, nil
		}
	}
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		names = append(names, k.Kind)
	}
	return Kind{}, fmt.Errorf("unknown application kind %q; known: %s", name, strings.Join(names, ", "))
}

func (c *Client) ns(n string) (string, error) {
	if n != "" {
		return n, nil
	}
	if c.Namespace != "" {
		return c.Namespace, nil
	}
	return "", fmt.Errorf("namespace is required (no default namespace in the kubeconfig context)")
}

func (c *Client) res(k Kind) schema.GroupVersionResource {
	return AppsGroupVersion.WithResource(k.Plural)
}

// List lists applications of a kind in a namespace.
func (c *Client) List(ctx context.Context, k Kind, namespace string) ([]unstructured.Unstructured, error) {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	l, err := c.dyn.Resource(c.res(k)).Namespace(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return l.Items, nil
}

// Get fetches one application.
func (c *Client) Get(ctx context.Context, k Kind, namespace, name string) (*unstructured.Unstructured, error) {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	return c.dyn.Resource(c.res(k)).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
}

// Events returns recent events about an object (best effort).
func (c *Client) Events(ctx context.Context, namespace, name string) []map[string]string {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil
	}
	l, err := c.dyn.Resource(eventsGVR).Namespace(ns).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.name=" + name})
	if err != nil {
		return nil
	}
	out := []map[string]string{}
	for _, e := range l.Items {
		t, _, _ := unstructured.NestedString(e.Object, "type")
		r, _, _ := unstructured.NestedString(e.Object, "reason")
		m, _, _ := unstructured.NestedString(e.Object, "message")
		ts, _, _ := unstructured.NestedString(e.Object, "lastTimestamp")
		out = append(out, map[string]string{"type": t, "reason": r, "message": m, "lastTimestamp": ts})
	}
	if len(out) > 20 {
		out = out[len(out)-20:]
	}
	return out
}

// Create creates an application. Never called with dryRun: on Cozystack v1.6 the aggregated API applied "dry-run" writes.
func (c *Client) Create(ctx context.Context, k Kind, namespace, name string, spec map[string]any) (*unstructured.Unstructured, error) {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": AppsGroupVersion.String(), "kind": k.Kind,
		"metadata": map[string]any{"name": name, "namespace": ns}, "spec": spec,
	}}
	return c.dyn.Resource(c.res(k)).Namespace(ns).Create(ctx, obj, metav1.CreateOptions{FieldManager: "cozystack-mcp"})
}

// MergePatch applies a targeted JSON merge patch to the spec, guarded by resourceVersion (optimistic concurrency).
func (c *Client) MergePatch(ctx context.Context, k Kind, namespace, name, resourceVersion string, specPatch map[string]any) (*unstructured.Unstructured, error) {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": resourceVersion}, "spec": specPatch})
	if err != nil {
		return nil, err
	}
	return c.dyn.Resource(c.res(k)).Namespace(ns).Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{FieldManager: "cozystack-mcp"})
}

// Delete deletes an application, guarded by resourceVersion.
func (c *Client) Delete(ctx context.Context, k Kind, namespace, name, resourceVersion string) error {
	ns, err := c.ns(namespace)
	if err != nil {
		return err
	}
	return c.dyn.Resource(c.res(k)).Namespace(ns).Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &resourceVersion}})
}

// Dynamic exposes the underlying client (for backups.cozystack.io objects).
func (c *Client) Dynamic() dynamic.Interface { return c.dyn }

var tenantNamespaceGVR = schema.GroupVersionResource{Group: "core.cozystack.io", Version: "v1alpha1", Resource: "tenantnamespaces"}

// TenantHostLabel carries the DNS apex of a tenant on its namespace.
const TenantHostLabel = "namespace.cozystack.io/host"

// TenantHost returns the DNS apex of a tenant namespace ("" when it cannot be read). Tenant roles cannot read Namespaces, but
// they can read their TenantNamespace (core.cozystack.io), which mirrors the namespace labels.
func (c *Client) TenantHost(ctx context.Context, namespace string) string {
	ns, err := c.ns(namespace)
	if err != nil {
		return ""
	}
	o, err := c.dyn.Resource(tenantNamespaceGVR).Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	return o.GetLabels()[TenantHostLabel]
}

// ClusterName is the label of the cluster this instance serves.
func (c *Client) ClusterName() string { return c.id.name() }
