package guard

import "testing"

func rule(fs []Finding, name string) *Finding {
	for i := range fs {
		if fs[i].Rule == name {
			return &fs[i]
		}
	}
	return nil
}

func TestPostgresRemovingUserNeedsBackup(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres",
		Old: map[string]any{"users": map[string]any{"app": map[string]any{}, "n8n": map[string]any{}}, "databases": map[string]any{"app": map[string]any{}}},
		New: map[string]any{"users": map[string]any{"app": map[string]any{}}, "databases": map[string]any{"app": map[string]any{}}}}
	fs := Check(c)
	if f := rule(fs, "postgres-removes-users-or-databases"); f == nil || f.Severity != Requires {
		t.Fatalf("want requires finding, got %+v", fs)
	}
	if !NeedsBackup(fs) {
		t.Fatal("NeedsBackup should be true")
	}
}

func TestPostgresAddingUserIsFine(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres",
		Old: map[string]any{"users": map[string]any{"app": map[string]any{}}},
		New: map[string]any{"users": map[string]any{"app": map[string]any{}, "erp": map[string]any{}}}}
	if fs := Check(c); len(fs) != 0 {
		t.Fatalf("want no findings, got %+v", fs)
	}
}

func TestSystemBucketBlocked(t *testing.T) {
	c := Change{Op: Create, Kind: "Postgres", New: map[string]any{"backup": map[string]any{"enabled": true, "useSystemBucket": true}, "storageClass": "replicated"}}
	if !Blocked(Check(c)) {
		t.Fatal("useSystemBucket must block")
	}
}

func TestStorageClassChangeBlocked(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{"storageClass": "replicated"}, New: map[string]any{"storageClass": "local"}}
	if !Blocked(Check(c)) {
		t.Fatal("storageClass change must block")
	}
}

func TestCreateWithoutStorageClassWarns(t *testing.T) {
	c := Change{Op: Create, Kind: "Redis", New: map[string]any{"storageClass": ""}}
	if f := rule(Check(c), "storage-class-local"); f == nil || f.Severity != Warn {
		t.Fatal("empty storageClass on create must warn")
	}
}

func TestTenantQuotasBlocked(t *testing.T) {
	c := Change{Op: Patch, Kind: "Tenant", Old: map[string]any{}, New: map[string]any{"resourceQuotas": map[string]any{"cpu": "10"}}}
	if !Blocked(Check(c)) {
		t.Fatal("tenant quotas must block")
	}
	unchanged := Change{Op: Patch, Kind: "Tenant", Old: map[string]any{"resourceQuotas": map[string]any{"cpu": "10"}}, New: map[string]any{"resourceQuotas": map[string]any{"cpu": "10"}, "etcd": true}}
	if Blocked(Check(unchanged)) {
		t.Fatal("existing quotas left unchanged must not block an unrelated patch")
	}
}

func TestDeletes(t *testing.T) {
	if !Blocked(Check(Change{Op: Delete, Kind: "Tenant"})) {
		t.Fatal("tenant delete must block")
	}
	if f := rule(Check(Change{Op: Delete, Kind: "Postgres"}), "stateful-delete"); f == nil {
		t.Fatal("stateful delete must warn")
	}
}

func TestShrinkBlocked(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{"size": "10Gi"}, New: map[string]any{"size": "5Gi"}}
	if !Blocked(Check(c)) {
		t.Fatal("shrink must block")
	}
	grow := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{"size": "10Gi"}, New: map[string]any{"size": "20Gi"}}
	if Blocked(Check(grow)) {
		t.Fatal("grow must not block")
	}
}

func TestInstanceTypeAndWildcard(t *testing.T) {
	if rule(Check(Change{Op: Create, Kind: "VMInstance", New: map[string]any{"instanceType": "n1.large"}}), "dedicated-cpu-instance-type") == nil {
		t.Fatal("n1 must warn")
	}
	k := Change{Op: Patch, Kind: "Kubernetes", Old: map[string]any{}, New: map[string]any{"addons": map[string]any{"ingressNginx": map[string]any{"hosts": []any{"*.example.com"}}}}}
	if rule(Check(k), "passthrough-exact-hosts") == nil {
		t.Fatal("wildcard host must warn")
	}
}

func TestPlatformTraps(t *testing.T) {
	if rule(Check(Change{Op: Create, Kind: "Bucket", New: map[string]any{"users": map[string]any{"velero": map[string]any{}}}}), "bucket-users-after-ready") == nil {
		t.Fatal("bucket with users on create should warn")
	}
	if rule(Check(Change{Op: Create, Kind: "Bucket", New: map[string]any{}}), "bucket-users-after-ready") != nil {
		t.Fatal("bucket without users should not warn")
	}
	if rule(Check(Change{Op: Create, Kind: "MariaDB", Name: "erp", New: map[string]any{"storageClass": "replicated"}}), "mariadb-use-primary-service") == nil {
		t.Fatal("mariadb create should warn about -primary")
	}
	if rule(Check(Change{Op: Create, Kind: "ClickHouse", New: map[string]any{"storageClass": "replicated"}}), "clickhouse-version") == nil {
		t.Fatal("clickhouse create should warn about version")
	}
	k := map[string]any{"addons": map[string]any{"ingressNginx": map[string]any{"enabled": true}}}
	if rule(Check(Change{Op: Patch, Kind: "Kubernetes", Old: k, New: k}), "tenant-ingress-real-ip") == nil {
		t.Fatal("ingress without forwarded headers should warn")
	}
	fixed := map[string]any{"addons": map[string]any{"ingressNginx": map[string]any{"enabled": true, "valuesOverride": map[string]any{"ingress-nginx": map[string]any{"controller": map[string]any{"config": map[string]any{"use-forwarded-headers": "true"}}}}}}}
	if rule(Check(Change{Op: Patch, Kind: "Kubernetes", Old: fixed, New: fixed}), "tenant-ingress-real-ip") != nil {
		t.Fatal("fixed ingress should not warn")
	}
}

func TestHarborEmptyStorageClassBlocked(t *testing.T) {
	c := Change{Op: Create, Kind: "Harbor", New: map[string]any{"storageClass": ""}}
	if f := rule(Check(c), "harbor-explicit-storage-class"); f == nil || f.Severity != Block {
		t.Fatal("Harbor without storageClass must block")
	}
	c.New["storageClass"] = "replicated"
	if rule(Check(c), "harbor-explicit-storage-class") != nil {
		t.Fatal("explicit storageClass must pass")
	}
}

func TestOpenBAOReplicasWarn(t *testing.T) {
	c := Change{Op: Create, Kind: "OpenBAO", New: map[string]any{"replicas": float64(3), "storageClass": "replicated"}}
	if rule(Check(c), "openbao-single-replica") == nil {
		t.Fatal("replicas>1 must warn")
	}
}

func TestDBUserPasswordWarns(t *testing.T) {
	c := Change{Op: Patch, Kind: "MariaDB", Old: map[string]any{}, New: map[string]any{"users": map[string]any{"app": map[string]any{"password": "x"}}}}
	if rule(Check(c), "db-user-password-ignored") == nil {
		t.Fatal("password in spec must warn")
	}
}

func TestPostgresSystemDatabaseBlocked(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{}, New: map[string]any{"databases": map[string]any{"postgres": map[string]any{}}}}
	if !Blocked(Check(c)) {
		t.Fatal("system database must block")
	}
}

func TestPostgresResourcesWarnsRestart(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres",
		Old: map[string]any{"resources": map[string]any{"memory": "1Gi"}},
		New: map[string]any{"resources": map[string]any{"memory": "2Gi"}}}
	if rule(Check(c), "postgres-restart-window") == nil {
		t.Fatal("resources change must warn about the restart")
	}
}

func TestVersionChangeIsMigration(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{"version": "v17"}, New: map[string]any{"version": "v18"}}
	if rule(Check(c), "version-change-is-migration") == nil {
		t.Fatal("version change must warn")
	}
}

func TestExternalExposureWarnsOnlyWhenTurnedOn(t *testing.T) {
	c := Change{Op: Patch, Kind: "Postgres", Old: map[string]any{"external": false}, New: map[string]any{"external": true}}
	if rule(Check(c), "external-exposure") == nil {
		t.Fatal("turning external on must warn")
	}
	c.Old["external"] = true
	if rule(Check(c), "external-exposure") != nil {
		t.Fatal("already external: no new warning")
	}
}

func TestClickHouseWithVersionNoWarn(t *testing.T) {
	c := Change{Op: Create, Kind: "ClickHouse", New: map[string]any{"version": "25.8", "storageClass": "replicated"}}
	if rule(Check(c), "clickhouse-version") != nil {
		t.Fatal("explicit version must not warn")
	}
}
