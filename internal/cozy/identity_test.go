package cozy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const execKubeconfig = `apiVersion: v1
kind: Config
current-context: tenant-a
clusters:
- {name: cozy-one, cluster: {server: "https://127.0.0.1:1"}}
- {name: cozy-two, cluster: {server: "https://127.0.0.1:2"}}
contexts:
- {name: tenant-a, context: {cluster: cozy-one, user: automation, namespace: tenant-a}}
- {name: tenant-b, context: {cluster: cozy-two, user: static, namespace: tenant-b}}
users:
- name: automation
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/false
      interactiveMode: Never
- {name: static, user: {token: not-a-real-token}}
`

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(execKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The failure that took the server down after a cluster reinstall: the credential plugin exits 1 and every tool answered
// with a bare "getting credentials: exec: ..." that read like a problem of the application.
func TestBrokenCredentialPluginIsExplained(t *testing.T) {
	c, err := New(Options{Kubeconfig: writeKubeconfig(t), ClusterName: "root"})
	if err != nil {
		t.Fatal(err)
	}
	id := c.Identity()
	if id.Context != "tenant-a" || id.Cluster != "cozy-one" || id.User != "automation" || id.ExecCommand != "/bin/false" || c.Namespace != "tenant-a" {
		t.Fatalf("identity: %+v ns=%s", id, c.Namespace)
	}
	_, err = c.Kinds(context.Background(), false)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := c.Explain(err).Error()
	for _, want := range []string{"CREDENTIALS FAILED", "/bin/false", `"automation"`, "cluster=root", "context=tenant-a", "-kubeconfig"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("explained error lacks %q: %s", want, msg)
		}
	}
	info := c.Info(context.Background())
	if len(info.Problems) != 1 || !strings.Contains(info.Problems[0], "CREDENTIALS FAILED") {
		t.Fatalf("Info must list the problem: %+v", info)
	}
}

func TestContextSelectsClusterAndIdentity(t *testing.T) {
	kc := writeKubeconfig(t)
	c, err := New(Options{Kubeconfig: kc, Context: "tenant-b"})
	if err != nil {
		t.Fatal(err)
	}
	id := c.Identity()
	if id.Cluster != "cozy-two" || id.Server != "https://127.0.0.1:2" || id.Auth != "bearer token" || c.Namespace != "tenant-b" || c.ClusterName() != "cozy-two" {
		t.Fatalf("identity: %+v", id)
	}
	if strings.Contains(id.String(), "not-a-real-token") {
		t.Fatal("the identity must never carry a credential")
	}
	if _, err := New(Options{Kubeconfig: kc, Context: "nope"}); err == nil || !strings.Contains(err.Error(), "tenant-a, tenant-b") {
		t.Fatalf("an unknown context must list the known ones: %v", err)
	}
	if _, err := New(Options{Kubeconfig: kc, AsGroups: []string{"g"}}); err == nil {
		t.Fatal("--as-group without --as must fail")
	}
	c, err = New(Options{Kubeconfig: kc, As: "probe", AsGroups: []string{"tenant-a-view"}})
	if err != nil || c.Identity().As != "probe" {
		t.Fatalf("impersonation: %v %+v", err, c)
	}
}

func TestExplainClasses(t *testing.T) {
	id := Identity{ClusterName: "root", Server: "https://api.example", User: "bot", Auth: "bearer token"}
	gr := schema.GroupResource{Group: "apps.cozystack.io", Resource: "postgreses"}
	cases := map[string]error{
		"NOT AUTHENTICATED":   apierrors.NewUnauthorized("token expired"),
		"FORBIDDEN":           apierrors.NewForbidden(gr, "db", errors.New("no")),
		"TLS FAILED":          errors.New(`Get "https://api.example": tls: failed to verify certificate: x509: certificate signed by unknown authority`),
		"NOT A COZYSTACK API": errors.New("the server could not find the requested resource"),
		"CLUSTER UNREACHABLE": errors.New(`Get "https://api.example": dial tcp 10.0.0.1:6443: connect: connection refused`),
	}
	for want, err := range cases {
		if got := explain(id, err); !strings.Contains(got, want) || !strings.Contains(got, "cluster=root") {
			t.Errorf("%v: want %q, got %s", err, want, got)
		}
	}
	nf := apierrors.NewNotFound(gr, "db")
	if got := explain(id, nf); got != nf.Error() {
		t.Errorf("an ordinary NotFound must stay as it is, got %s", got)
	}
}

func TestImmutableAndUnknownFields(t *testing.T) {
	sch := []byte(`{"type":"object","properties":{
	  "storageClass":{"type":"string","default":"replicated","x-kubernetes-validations":[{"rule":"self == oldSelf","message":"immutable"}]},
	  "size":{"type":"string"},
	  "addons":{"type":"object","properties":{"certManager":{"type":"object","properties":{"enabled":{"type":"boolean"},
	     "valuesOverride":{"type":"object","x-kubernetes-preserve-unknown-fields":true}}}}},
	  "users":{"type":"object","additionalProperties":{"type":"object","properties":{"replication":{"type":"boolean"}}}},
	  "disks":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"}}}}}}`)
	old := map[string]any{"size": "1Gi"}
	if got := ImmutableChanges(sch, old, map[string]any{"size": "2Gi", "storageClass": "replicated"}); len(got) != 0 {
		t.Fatalf("setting an immutable field to its default is no change: %v", got)
	}
	if got := ImmutableChanges(sch, old, map[string]any{"storageClass": "local"}); len(got) != 1 || got[0] != "storageClass" {
		t.Fatalf("want storageClass, got %v", got)
	}
	spec := map[string]any{"size": "1Gi", "nodeGroups": map[string]any{"md0": map[string]any{}},
		"addons": map[string]any{"certManager": map[string]any{"enabled": true, "valuesOverride": map[string]any{"anything": 1}, "typo": 1}},
		"users":  map[string]any{"app": map[string]any{"replication": true, "passwrd": "x"}},
		"disks":  []any{map[string]any{"name": "a", "bus": "sata"}}}
	got := strings.Join(UnknownFields(sch, spec), " ")
	if got != "addons.certManager.typo disks[].bus nodeGroups users.app.passwrd" {
		t.Fatalf("unknown fields: %q", got)
	}
}
