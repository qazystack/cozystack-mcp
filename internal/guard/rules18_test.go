package guard

import (
	"strings"
	"testing"
)

type m = map[string]any

func TestReplicatedVolumeAlertsNote(t *testing.T) {
	fs := Check(Change{Op: Create, Kind: "Redis", Name: "x", New: m{"storageClass": "replicated", "size": "1Gi"}})
	f := rule(fs, "replicated-volume-alerts")
	if f == nil || f.Severity != Info || !strings.Contains(f.Message, "silence add") {
		t.Fatalf("want an info note with the silence command, got %+v", fs)
	}
	if Blocked(fs) {
		t.Fatal("a note must not block")
	}
	if rule(Check(Change{Op: Create, Kind: "Redis", New: m{"storageClass": "local"}}), "replicated-volume-alerts") != nil {
		t.Fatal("node-local volumes raise no DRBD alerts")
	}
	if rule(Check(Change{Op: Delete, Kind: "Postgres", Old: m{"storageClass": "replicated-3"}}), "replicated-volume-alerts") == nil {
		t.Fatal("deleting replicated volumes must give the note")
	}
	if rule(Check(Change{Op: Create, Kind: "Bucket", New: m{}}), "replicated-volume-alerts") != nil {
		t.Fatal("a Bucket has no volume")
	}
	if rule(Check(Change{Op: Patch, Kind: "Postgres", Old: m{"replicas": 2.0, "storageClass": "replicated"}, New: m{"replicas": 3.0, "storageClass": "replicated"}}), "replicated-volume-alerts") == nil {
		t.Fatal("a new replica is a new volume")
	}
	old := SilenceHint
	SilenceHint = "site-silence.sh 10m"
	defer func() { SilenceHint = old }()
	if f := rule(Check(Change{Op: Create, Kind: "VMDisk", New: m{"storageClass": "replicated"}}), "replicated-volume-alerts"); f == nil || !strings.Contains(f.Message, "site-silence.sh") {
		t.Fatal("the site hint must be used")
	}
}

func TestTenantQuotas18(t *testing.T) {
	if !Blocked(Check(Change{Op: Patch, Kind: "Tenant", Old: m{}, New: m{"resourceQuotas": m{"cpu": "8", "pods": "100"}}})) {
		t.Fatal("a cpu quota renders the LimitRange: block")
	}
	fs := Check(Change{Op: Patch, Kind: "Tenant", Old: m{}, New: m{"resourceQuotas": m{"services.loadbalancers": "0"}}})
	if Blocked(fs) || rule(fs, "tenant-resource-quotas") == nil {
		t.Fatalf("a quota without cpu/memory is a warning on v1.8, got %+v", fs)
	}
}

func TestMemoryNeedsUnit(t *testing.T) {
	if !Blocked(Check(Change{Op: Create, Kind: "Redis", New: m{"storageClass": "replicated", "resources": m{"cpu": "1", "memory": "8"}}})) {
		t.Fatal("memory 8 (bytes) must block")
	}
	if !Blocked(Check(Change{Op: Create, Kind: "Redis", New: m{"storageClass": "replicated", "resources": m{"memory": 2.0}}})) {
		t.Fatal("numeric memory 2 must block")
	}
	for _, ok := range []string{"512Mi", "2Gi", "1G", ""} {
		if rule(Check(Change{Op: Create, Kind: "Redis", New: m{"storageClass": "replicated", "resources": m{"memory": ok}}}), "memory-needs-unit") != nil {
			t.Fatalf("%q is fine", ok)
		}
	}
	if rule(Check(Change{Op: Patch, Kind: "Tenant", Old: m{}, New: m{"resourceQuotas": m{"memory": "8"}}}), "memory-needs-unit") != nil {
		t.Fatal("tenant quotas are not app resources")
	}
}

func TestPostgresCreateRole(t *testing.T) {
	if !Blocked(Check(Change{Op: Create, Kind: "Postgres", New: m{"storageClass": "replicated", "users": m{"a": m{"createRole": true}}}})) {
		t.Fatal("createRole must block on create")
	}
	c := Change{Op: Patch, Kind: "Postgres", Old: m{"users": m{"a": m{"createRole": true}}}, New: m{"users": m{"a": m{"createRole": true}, "b": m{}}}}
	if rule(Check(c), "postgres-no-createrole") != nil {
		t.Fatal("an existing createRole is not introduced by this patch")
	}
}

func TestVersionDowngrade(t *testing.T) {
	for kind, vs := range map[string][2]string{"ClickHouse": {"v25.8", "v24.9"}, "Kafka": {"v4.3", "v4.2"}, "Postgres": {"v18", "v17"}, "Kubernetes": {"v1.34", "v1.33"}} {
		if !Blocked(Check(Change{Op: Patch, Kind: kind, Old: m{"version": vs[0]}, New: m{"version": vs[1]}})) {
			t.Fatalf("%s %s -> %s must block", kind, vs[0], vs[1])
		}
		fs := Check(Change{Op: Patch, Kind: kind, Old: m{"version": vs[1]}, New: m{"version": vs[0]}})
		if Blocked(fs) || rule(fs, "version-change-is-migration") == nil {
			t.Fatalf("%s upgrade is a warning, got %+v", kind, fs)
		}
	}
	if compareVersions("v1.10", "v1.9") != 1 || compareVersions("v24.9", "v25.3") != -1 || compareVersions("latest", "v1") != 0 {
		t.Fatal("compareVersions")
	}
}

func TestClickHouseDefaultVersionWarns(t *testing.T) {
	if rule(Check(Change{Op: Create, Kind: "ClickHouse", New: m{"version": "v24.9", "storageClass": "replicated"}}), "clickhouse-version") == nil {
		t.Fatal("v24.9 must warn")
	}
	if rule(Check(Change{Op: Create, Kind: "ClickHouse", New: m{"version": "v25.8", "storageClass": "replicated"}}), "clickhouse-version") != nil {
		t.Fatal("v25.8 is a choice")
	}
}

func TestKubernetesNodes(t *testing.T) {
	if !Blocked(Check(Change{Op: Create, Kind: "KubernetesNodes", Name: "workers", New: m{"cluster": "dev", "storageClass": "replicated"}})) {
		t.Fatal("the pool name must start with the cluster name")
	}
	if !Blocked(Check(Change{Op: Create, Kind: "KubernetesNodes", Name: "dev-md0", New: m{"storageClass": "replicated"}})) {
		t.Fatal("cluster is required")
	}
	fs := Check(Change{Op: Create, Kind: "KubernetesNodes", Name: "dev-md0", New: m{"cluster": "dev", "storageClass": "replicated", "maxReplicas": 3.0,
		"talos": m{"sysctls": m{"user.max_user_namespaces": "11255"}}}})
	if Blocked(fs) || rule(fs, "kubernetes-nodes-sysctls") == nil || rule(fs, "kubernetes-nodes-capacity") == nil || rule(fs, "replicated-volume-alerts") == nil {
		t.Fatalf("valid pool: want sysctl warning + notes, got %+v", fs)
	}
	if !Blocked(Check(Change{Op: Create, Kind: "KubernetesNodes", Name: "dev-md0", New: m{"cluster": "dev", "talos": m{"sysctls": m{"user.max_user_namespaces": 11255.0}}}})) {
		t.Fatal("a numeric sysctl must block (Talos wants strings)")
	}
	old := m{"cluster": "dev", "instanceType": "u1.large", "minReplicas": 1.0, "maxReplicas": 3.0, "talos": m{"version": "v1.13.12"}}
	roll := Check(Change{Op: Patch, Kind: "KubernetesNodes", Name: "dev-md0", Old: old,
		New: m{"cluster": "dev", "instanceType": "u1.xlarge", "minReplicas": 1.0, "maxReplicas": 3.0, "talos": m{"version": "v1.13.12", "sysctls": m{"a.b": "1"}}}})
	if f := rule(roll, "kubernetes-nodes-roll"); f == nil || !strings.Contains(f.Message, "instanceType, talos") {
		t.Fatalf("want a roll warning naming the fields, got %+v", roll)
	}
	scale := Check(Change{Op: Patch, Kind: "KubernetesNodes", Name: "dev-md0", Old: old,
		New: m{"cluster": "dev", "instanceType": "u1.large", "minReplicas": 2.0, "maxReplicas": 4.0, "talos": m{"version": "v1.13.12"}}})
	if rule(scale, "kubernetes-nodes-roll") != nil {
		t.Fatalf("scaling does not replace workers, got %+v", scale)
	}
	pause := Check(Change{Op: Patch, Kind: "KubernetesNodes", Name: "dev-md0", Old: old, New: m{"cluster": "dev", "instanceType": "u1.large", "minReplicas": 0.0, "maxReplicas": 0.0, "talos": m{"version": "v1.13.12"}}})
	if rule(pause, "kubernetes-nodes-pause") == nil {
		t.Fatal("maxReplicas 0 pauses the pool")
	}
	if f := rule(Check(Change{Op: Delete, Kind: "Kubernetes", Old: m{}}), "stateful-delete"); f == nil || !strings.Contains(f.Message, "KubernetesNodes") {
		t.Fatal("deleting a cluster names its pools and volumes")
	}
}

func TestOpenBAOSeal(t *testing.T) {
	if rule(Check(Change{Op: Create, Kind: "OpenBAO", New: m{"storageClass": "replicated", "replicas": 1.0}}), "openbao-shamir-manual-unseal") == nil {
		t.Fatal("shamir default must warn about manual unseal")
	}
	if !Blocked(Check(Change{Op: Create, Kind: "OpenBAO", New: m{"storageClass": "replicated", "seal": m{"type": "static"}}})) {
		t.Fatal("static seal needs secretName and keyId")
	}
	fs := Check(Change{Op: Create, Kind: "OpenBAO", New: m{"storageClass": "replicated", "seal": m{"type": "static", "secretName": "bao-unseal", "keyId": "k1"}}})
	if Blocked(fs) || rule(fs, "openbao-static-seal") == nil || rule(fs, "openbao-shamir-manual-unseal") != nil {
		t.Fatalf("static seal: want the Secret warning only, got %+v", fs)
	}
	old := m{"seal": m{"type": "shamir"}}
	if !Blocked(Check(Change{Op: Patch, Kind: "OpenBAO", Old: old, New: m{"seal": m{"type": "static", "secretName": "s", "keyId": "k"}}})) {
		t.Fatal("a seal type change without allowMigration must block")
	}
	if Blocked(Check(Change{Op: Patch, Kind: "OpenBAO", Old: old, New: m{"seal": m{"type": "static", "secretName": "s", "keyId": "k", "allowMigration": true}}})) {
		t.Fatal("with allowMigration it is a warning")
	}
}

func TestKafkaBucketVM(t *testing.T) {
	if rule(Check(Change{Op: Create, Kind: "Kafka", New: m{"external": true}}), "kafka-external-needs-users") == nil {
		t.Fatal("external kafka without users")
	}
	if rule(Check(Change{Op: Create, Kind: "Kafka", New: m{"external": true, "users": m{"app": m{}}}}), "kafka-external-needs-users") != nil {
		t.Fatal("users declared")
	}
	if rule(Check(Change{Op: Patch, Kind: "Bucket", Old: m{}, New: m{"publicRead": true}}), "bucket-public-read") == nil {
		t.Fatal("publicRead must warn")
	}
	d := func(names ...string) []any {
		var out []any
		for _, n := range names {
			out = append(out, m{"name": n})
		}
		return out
	}
	if !Blocked(Check(Change{Op: Patch, Kind: "VMInstance", Old: m{"disks": d("system", "data")}, New: m{"disks": d("data", "system")}})) {
		t.Fatal("reordering disks must block")
	}
	fs := Check(Change{Op: Patch, Kind: "VMInstance", Old: m{"disks": d("system"), "cloudInitSeed": "a"}, New: m{"disks": d("system", "data"), "cloudInitSeed": "b"}})
	if Blocked(fs) || rule(fs, "vm-cloud-init-seed") == nil {
		t.Fatalf("appending a disk is fine, a seed change warns: %+v", fs)
	}
	if !Blocked(Check(Change{Op: Patch, Kind: "VMDisk", Old: m{"source": m{"image": m{"name": "ubuntu"}}}, New: m{"source": m{"image": m{"name": "debian"}}}})) {
		t.Fatal("VMDisk source is immutable")
	}
}

func TestHostUnderTenantApex(t *testing.T) {
	c := Change{Op: Create, Kind: "Harbor", Name: "r", TenantHost: "acme.example.org", New: m{"storageClass": "replicated", "host": "registry.example.org"}}
	if rule(Check(c), "host-under-tenant-apex") == nil {
		t.Fatal("a host in the parent's domain must warn")
	}
	c.New["host"] = "registry.acme.example.org"
	if rule(Check(c), "host-under-tenant-apex") != nil {
		t.Fatal("a host under the apex is fine")
	}
	k := Change{Op: Patch, Kind: "Kubernetes", TenantHost: "acme.example.org",
		Old: m{"addons": m{"ingressNginx": m{"hosts": []any{"old.other.org"}}}},
		New: m{"addons": m{"ingressNginx": m{"hosts": []any{"old.other.org", "*.apps.acme.example.org", "shop.example.com"}}}}}
	f := rule(Check(k), "host-under-tenant-apex")
	if f == nil || !strings.Contains(f.Message, "shop.example.com") {
		t.Fatalf("only the new foreign host is reported, got %+v", Check(k))
	}
	c.TenantHost = ""
	c.New["host"] = "x.example.org"
	if rule(Check(c), "host-under-tenant-apex") != nil {
		t.Fatal("unknown apex: no finding")
	}
}
