// Package guard holds the safety rules that every planned write passes through. The rules come from operating Cozystack
// v1.6 - v1.8 in production and from its release notes; each one names the incident class it prevents. A "block" finding stops the write; a "warn" finding is shown
// in the plan and must be acknowledged by the human who approves it.
package guard

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

type Severity string

const (
	Block Severity = "block"
	Warn  Severity = "warn"
	// Requires means the write is allowed only with extra evidence (e.g. a fresh BackupJob); the tool checks it.
	Requires Severity = "requires"
	// Info is an operational note for the human (e.g. "alerts will fire"): it neither blocks nor signals a risk to data.
	Info Severity = "info"
)

type Finding struct {
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
}

type Op string

const (
	Create Op = "create"
	Patch  Op = "patch"
	Delete Op = "delete"
)

// Change is a planned write. Old is the live spec (nil on create); New is the spec after the write (nil on delete).
type Change struct {
	Op   Op
	Kind string // application kind, e.g. "Postgres"
	Name string
	Old  map[string]any
	New  map[string]any
	// TenantHost is the DNS apex of the tenant the app lives in ("" when unknown): hostnames are checked against it.
	TenantHost string
}

// statefulKinds lose data when deleted.
var statefulKinds = map[string]bool{
	"Postgres": true, "MySQL": true, "MariaDB": true, "ClickHouse": true, "Redis": true, "Kafka": true, "RabbitMQ": true,
	"NATS": true, "FerretDB": true, "MongoDB": true, "Bucket": true, "VMDisk": true, "VMInstance": true, "VirtualMachine": true,
	"Kubernetes": true, "OpenSearch": true, "FoundationDB": true, "Etcd": true, "Qdrant": true, "Valkey": true, "Harbor": true,
	"OpenBAO": true, "SeaweedFS": true, "Monitoring": true,
}

// Check runs every rule.
func Check(c Change) []Finding {
	var f []Finding
	for _, r := range rules {
		f = append(f, r(c)...)
	}
	return f
}

// Blocked reports whether any finding blocks the write.
func Blocked(fs []Finding) bool {
	for _, f := range fs {
		if f.Severity == Block {
			return true
		}
	}
	return false
}

// NeedsBackup reports whether a fresh BackupJob is required.
func NeedsBackup(fs []Finding) bool {
	for _, f := range fs {
		if f.Severity == Requires && f.Rule == "postgres-removes-users-or-databases" {
			return true
		}
	}
	return false
}

var rules = []func(Change) []Finding{
	postgresDropsUsersOrDatabases,
	systemBucket,
	storageClassImmutable,
	tenantResourceQuotas,
	deleteRules,
	sizeShrink,
	dedicatedCPUInstanceTypes,
	wildcardPassthroughHosts,
	bucketUsersOnCreate,
	mariadbPrimaryService,
	clickhouseVersion,
	tenantIngressRealIP,
	harborStorageClass,
	openbaoReplicas,
	dbUserPasswords,
	postgresSystemDatabases,
	postgresRestart,
	versionIsMigration,
	externalExposure,
	// v0.6.0: Cozystack v1.8
	memoryWithoutUnit,
	postgresCreateRole,
	versionDowngrade,
	kubernetesNodesPool,
	openbaoSeal,
	kafkaExternalUsers,
	bucketPublicRead,
	vmInstanceDisksAndCloudInit,
	vmDiskSource,
	hostUnderTenantApex,
	harborPublicIngress,
	replicatedVolumeAlerts,
}

// postgresDropsUsersOrDatabases: the Postgres app's init-job DROPS databases and users that disappear from the spec.
func postgresDropsUsersOrDatabases(c Change) []Finding {
	if c.Kind != "Postgres" || c.Op != Patch {
		return nil
	}
	var removed []string
	for _, field := range []string{"users", "databases"} {
		oldM, _ := c.Old[field].(map[string]any)
		newM, _ := c.New[field].(map[string]any)
		for k := range oldM {
			if _, ok := newM[k]; !ok {
				removed = append(removed, field+"."+k)
			}
		}
	}
	if len(removed) == 0 {
		return nil
	}
	return []Finding{{Rule: "postgres-removes-users-or-databases", Severity: Requires, Message: fmt.Sprintf(
		"removes %s: the Postgres init-job DROPS them (data is gone). Run a BackupJob for this Postgres first and pass its name as backupJob.",
		strings.Join(removed, ", "))}}
}

// systemBucket: backup.useSystemBucket is unsafe on v1.6 (platform bucket, shared credentials).
func systemBucket(c Change) []Finding {
	if c.New == nil {
		return nil
	}
	if v, ok := dig(c.New, "backup", "useSystemBucket").(bool); ok && v {
		return []Finding{{Rule: "no-system-bucket", Severity: Block, Message: "backup.useSystemBucket=true is not allowed: use a tenant Bucket with its own credentials."}}
	}
	return nil
}

// storageClassImmutable: storageClass cannot change after creation; empty means "local" (a single copy).
func storageClassImmutable(c Change) []Finding {
	var f []Finding
	for _, path := range findKeys(c.New, "storageClass") {
		newV, _ := dig(c.New, path...).(string)
		switch c.Op {
		case Patch:
			oldV, _ := dig(c.Old, path...).(string)
			if oldV != newV {
				f = append(f, Finding{Rule: "storage-class-immutable", Severity: Block, Message: fmt.Sprintf(
					"%s changes %q -> %q: storageClass is immutable; recreate the app (with a backup) instead.", strings.Join(path, "."), oldV, newV)})
			}
		case Create:
			switch {
			case newV == "":
				f = append(f, Finding{Rule: "storage-class-local", Severity: Warn, Message: fmt.Sprintf(
					"%s is empty: the app gets whatever class is the cluster default at that moment (\"local\" = a single copy on one node on a default install), and storageClass cannot be changed later. Name the class explicitly (\"replicated\" for anything that matters).", strings.Join(path, "."))})
			case strings.HasPrefix(newV, "local"):
				f = append(f, Finding{Rule: "storage-class-local", Severity: Warn, Message: fmt.Sprintf(
					"%s is %q: data has a single copy on one node (lost with the node, no live migration). Use \"replicated\" for anything that matters; \"local\" only where the app replicates itself. Since v1.8 replicas of Redis, Valkey, etcd and monitoring stores are spread over nodes with a hard rule, so a node-local replica cannot move.", strings.Join(path, "."), newV)})
			}
		}
	}
	return f
}

// tenantResourceQuotas: a quota that bounds cpu, memory or ephemeral-storage also renders LimitRange "tenant-range-limits"
// (defaults 250m CPU / 128Mi memory per container), which rejected every new virt-launcher pod on v1.6 (no VM could start).
// Since v1.8 the LimitRange defaults only the resources the quota bounds, so other quotas (object counts, load balancers) are
// a warning.
func tenantResourceQuotas(c Change) []Finding {
	if c.Kind != "Tenant" || c.New == nil {
		return nil
	}
	q, ok := c.New["resourceQuotas"].(map[string]any)
	if !ok || len(q) == 0 {
		return nil
	}
	if c.Op == Patch && reflect.DeepEqual(c.Old["resourceQuotas"], c.New["resourceQuotas"]) {
		return nil
	}
	var compute []string
	for k := range q {
		if strings.Contains(k, "cpu") || strings.Contains(k, "memory") || strings.Contains(k, "ephemeral-storage") {
			compute = append(compute, k)
		}
	}
	sort.Strings(compute)
	if len(compute) > 0 {
		return []Finding{{Rule: "tenant-no-resource-quotas", Severity: Block, Message: fmt.Sprintf(
			"resourceQuotas %s: a quota on cpu, memory or ephemeral-storage also renders LimitRange tenant-range-limits (default limits 250m CPU / 128Mi memory per container). On v1.6 that rejected every new VM pod in the tenant. Do not set it on a tenant that runs VMs or tenant Kubernetes workers until it has been proven on a throwaway tenant of this Cozystack version; the platform owner sets it outside this tool.",
			strings.Join(compute, ", "))}}
	}
	return []Finding{{Rule: "tenant-resource-quotas", Severity: Warn, Message: "resourceQuotas changes: since v1.8 a quota that does not bound cpu, memory or ephemeral-storage renders no LimitRange defaults (older versions rendered 250m/128Mi defaults for any quota and VMs stopped starting). Sub-tenants are held to this quota too. Check `kubectl get limitrange` in the tenant after the change."}}
}

func deleteRules(c Change) []Finding {
	if c.Op != Delete {
		return nil
	}
	switch {
	case c.Kind == "Tenant":
		return []Finding{{Rule: "no-tenant-delete", Severity: Block, Message: "deleting a Tenant deletes everything in it; do it from the dashboard with the owner present."}}
	case c.Kind == "Kubernetes":
		return []Finding{{Rule: "stateful-delete", Severity: Warn, Message: "deleting a tenant Kubernetes cluster deletes its control plane, its own etcd (v1.8), every worker and EVERY PersistentVolume of the cluster. Delete its KubernetesNodes pools first, and make sure backups of the data inside (Velero, database dumps) are restorable and stored outside it."}}
	case c.Kind == "KubernetesNodes":
		return []Finding{{Rule: "stateful-delete", Severity: Warn, Message: "deleting a worker pool deletes its worker VMs: pods are evicted and anything stored only on a worker's local disk is lost. Check that the remaining pools can take the load (and the ingress role, if this pool had it)."}}
	case statefulKinds[c.Kind]:
		return []Finding{{Rule: "stateful-delete", Severity: Warn, Message: fmt.Sprintf("%s holds data: deleting it deletes its volumes/objects. Make sure a restorable backup exists.", c.Kind)}}
	}
	return nil
}

// sizeShrink: volumes cannot shrink.
func sizeShrink(c Change) []Finding {
	if c.Op != Patch {
		return nil
	}
	var f []Finding
	for _, path := range findKeys(c.New, "size") {
		oldV, ok1 := dig(c.Old, path...).(string)
		newV, ok2 := dig(c.New, path...).(string)
		if ok1 && ok2 && oldV != newV {
			o, e1 := parseQuantity(oldV)
			n, e2 := parseQuantity(newV)
			if e1 == nil && e2 == nil && n < o {
				f = append(f, Finding{Rule: "no-volume-shrink", Severity: Block, Message: fmt.Sprintf("%s shrinks %s -> %s: volumes cannot shrink.", strings.Join(path, "."), oldV, newV)})
			}
		}
	}
	return f
}

// dedicatedCPUInstanceTypes: n1.* / cx1.* need dedicated-CPU + hugepages nodes.
func dedicatedCPUInstanceTypes(c Change) []Finding {
	var f []Finding
	for _, path := range findKeys(c.New, "instanceType") {
		v, _ := dig(c.New, path...).(string)
		if strings.HasPrefix(v, "n1.") || strings.HasPrefix(v, "cx1.") {
			f = append(f, Finding{Rule: "dedicated-cpu-instance-type", Severity: Warn, Message: fmt.Sprintf("%s=%s needs dedicated-CPU + hugepages nodes; prefer u1.* unless the cluster has them.", strings.Join(path, "."), v)})
		}
	}
	return f
}

// wildcardPassthroughHosts: tenant Kubernetes ingress passthrough matches exact names only.
func wildcardPassthroughHosts(c Change) []Finding {
	if c.Kind != "Kubernetes" || c.New == nil {
		return nil
	}
	hosts, _ := dig(c.New, "addons", "ingressNginx", "hosts").([]any)
	for _, h := range hosts {
		if s, _ := h.(string); strings.HasPrefix(s, "*.") {
			return []Finding{{Rule: "passthrough-exact-hosts", Severity: Warn, Message: fmt.Sprintf("%q: TLS passthrough matches exact names only; a wildcard is terminated at the parent with a fake cert (use a tunnel or a dedicated IP).", s)}}
		}
	}
	return nil
}

// bucketUsersOnCreate: users declared together with a new Bucket can get S3 keys the backend never registers (the BucketAccess
// races the bucket: event WaitingForBucket, then InvalidAccessKeyId). Found 2026-10-22 on v1.6.2.
func bucketUsersOnCreate(c Change) []Finding {
	if c.Kind != "Bucket" || c.Op != Create || c.New == nil {
		return nil
	}
	if users, _ := c.New["users"].(map[string]any); len(users) > 0 {
		return []Finding{{Rule: "bucket-users-after-ready", Severity: Warn, Message: "create the Bucket without users, wait for Ready, then add users with a merge patch: users created together with the bucket can get keys S3 rejects (InvalidAccessKeyId). Test the keys (write + delete) before using them. Fixed in v1.7.1 (COSI driver v0.4.0); keys lost before stay lost. Since v1.8 read the keys with `kubectl get tenantsecret`, not `get secret`."}}
	}
	return nil
}

// mariadbPrimaryService: the plain mariadb-<name> Service also reaches the read-only replica.
func mariadbPrimaryService(c Change) []Finding {
	if c.Kind != "MariaDB" || c.Op != Create {
		return nil
	}
	return []Finding{{Rule: "mariadb-use-primary-service", Severity: Warn, Message: fmt.Sprintf("point writers at mariadb-%s-primary: the plain mariadb-%s Service also routes to the read-only replica (ERROR 1290 --read-only mid-transaction).", c.Name, c.Name)}}
}

// clickhouseVersion: the app defaults to ClickHouse 24.9 (v1.6 - v1.8); some consumers need newer server features.
func clickhouseVersion(c Change) []Finding {
	if c.Kind != "ClickHouse" || c.Op != Create {
		return nil
	}
	if v, _ := c.New["version"].(string); v != "" && v != "v24.9" {
		return nil
	}
	return []Finding{{Rule: "clickhouse-version", Severity: Warn, Message: "version is the default v24.9: Langfuse v4 and other recent consumers fail on it (they need ClickHouse 25.x). Cozystack v1.8 offers v25.3 and v25.8 (see describe_app_kind ClickHouse); choose the version now, because it can only be raised later, never lowered."}}
}

// tenantIngressRealIP: with --enable-ssl-passthrough every HTTPS request reaches the tenant ingress from 127.0.0.1.
func tenantIngressRealIP(c Change) []Finding {
	if c.Kind != "Kubernetes" || c.New == nil {
		return nil
	}
	if enabled, _ := dig(c.New, "addons", "ingressNginx", "enabled").(bool); !enabled {
		return nil
	}
	cfg, _ := dig(c.New, "addons", "ingressNginx", "valuesOverride", "ingress-nginx", "controller", "config").(map[string]any)
	if cfg != nil && cfg["use-forwarded-headers"] == "true" {
		return nil
	}
	return []Finding{{Rule: "tenant-ingress-real-ip", Severity: Warn, Message: "behind a Cloudflare Tunnel on :443 the tenant ingress-nginx (ssl-passthrough) sees every client as 127.0.0.1; set addons.ingressNginx.valuesOverride.ingress-nginx.controller.config {use-forwarded-headers: \"true\", forwarded-for-header: CF-Connecting-IP, proxy-real-ip-cidr: \"127.0.0.1/32,<pod CIDR>\"}. Also note: the v1.6.2 tenant ingress-nginx is v1.11.2 (before the CVE-2025-1974 fix) with snippet annotations on."}}
}

// harborStorageClass: an empty storageClass on Harbor (v1.6.2) renders the trivy StatefulSet's volumeClaimTemplate without a class
// on install; the next upgrade injects the live class, fails "StatefulSet spec immutable" and loops upgrade -> rollback.
func harborStorageClass(c Change) []Finding {
	if c.Kind != "Harbor" || c.Op != Create || c.New == nil {
		return nil
	}
	if v, _ := c.New["storageClass"].(string); v == "" {
		return []Finding{{Rule: "harbor-explicit-storage-class", Severity: Block, Message: "Harbor needs an explicit storageClass (it is immutable): with an empty one the trivy StatefulSet looped upgrade -> rollback on the next change or platform update (v1.6), and the class would depend on the cluster default of the day."}}
	}
	return nil
}

// openbaoReplicas: OpenBAO with replicas > 1 hangs at startup on v1.6 (cozystack#2793).
func openbaoReplicas(c Change) []Finding {
	if c.Kind != "OpenBAO" || c.New == nil {
		return nil
	}
	if n, ok := num(c.New["replicas"]); ok && n > 1 {
		return []Finding{{Rule: "openbao-single-replica", Severity: Warn, Message: fmt.Sprintf("replicas=%v: OpenBAO with more than one replica (Raft HA) hung at startup on v1.6 (cozystack#2793) and no later release note says it was fixed; with the default Shamir seal every replica also has to be unsealed by hand after each restart. Use 1 replica on storageClass replicated, or prove HA on a throwaway instance first. Switching between 1 and more replicas later is a data migration (file -> Raft).", c.New["replicas"])}}
	}
	return nil
}

// dbUserPasswords: users[].password is ignored since v1.7.0. On v1.8 Postgres passwords are not readable from
// <release>-credentials any more either: they are minted through the credentials API.
func dbUserPasswords(c Change) []Finding {
	if (c.Kind != "Postgres" && c.Kind != "MariaDB") || c.New == nil {
		return nil
	}
	users, _ := c.New["users"].(map[string]any)
	var set []string
	for name, u := range users {
		if um, _ := u.(map[string]any); um != nil {
			if pw, _ := um["password"].(string); pw != "" {
				set = append(set, name)
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	sort.Strings(set)
	how := "Read the generated one from the tenantsecret <release>-credentials."
	if c.Kind == "Postgres" {
		how = "On v1.8 a Postgres password is minted on the user's Credential (core.cozystack.io credentials, subresource mint; shown once) and <release>-credentials no longer holds it; on v1.7 read the generated one from the tenantsecret <release>-credentials."
	}
	return []Finding{{Rule: "db-user-password-ignored", Severity: Warn, Message: fmt.Sprintf("users %s set a password in the spec: it is readable by every tenant viewer and it is ignored since v1.7.0. Remove it. %s", strings.Join(set, ", "), how)}}
}

// postgresSystemDatabases: declaring postgres/template0/template1 under databases fails the init job on every upgrade (v1.6) and
// is refused at render since v1.7.1.
func postgresSystemDatabases(c Change) []Finding {
	if c.Kind != "Postgres" || c.New == nil {
		return nil
	}
	dbs, _ := c.New["databases"].(map[string]any)
	for _, sys := range []string{"postgres", "template0", "template1"} {
		if _, ok := dbs[sys]; ok {
			return []Finding{{Rule: "postgres-no-system-databases", Severity: Block, Message: fmt.Sprintf("databases.%s is a system database: the init job fails on it on every upgrade (v1.6) and v1.7.1 refuses the release. Use an own database name.", sys)}}
		}
	}
	return nil
}

// postgresRestart: changing resources restarts the pods; the primary restarts in place without a switchover (~3 min not ready,
// measured 2026-10-24 on v1.6), and apps whose liveness needs the DB crash-loop meanwhile.
func postgresRestart(c Change) []Finding {
	if c.Kind != "Postgres" || c.Op != Patch {
		return nil
	}
	for _, k := range []string{"resources", "resourcesPreset", "replicas", "quorum", "postgresql"} {
		if !reflect.DeepEqual(c.Old[k], c.New[k]) {
			return []Finding{{Rule: "postgres-restart-window", Severity: Warn, Message: fmt.Sprintf("%s changes: the pods restart and the primary restarts in place without a switchover (~3 min not ready on v1.6). Every app on this Postgres is down for ~5 min: run a BackupJob and pick a window.", k)}}
		}
	}
	return nil
}

// versionIsMigration: a version field of a managed app (Postgres major, tenant Kubernetes) is a migration, not an update.
func versionIsMigration(c Change) []Finding {
	if c.Op != Patch || c.Old == nil || c.New == nil {
		return nil
	}
	o, n := c.Old["version"], c.New["version"]
	if o == nil || reflect.DeepEqual(o, n) {
		return nil
	}
	return []Finding{{Rule: "version-change-is-migration", Severity: Warn, Message: fmt.Sprintf("version %v -> %v: for a managed app this is a migration, not an update (Postgres major = new instance + dump/restore; Kubernetes = control-plane roll, then raise each KubernetesNodes pool, which must never be ahead of its cluster and rolls its workers; ClickHouse and Kafka can only go up). Test a backup restore first and get the owner's yes.", o, n)}}
}

// externalExposure: external: true gives the app a public IP; since v1.7.0 external Postgres refuses plaintext and Redis needs TLS.
func externalExposure(c Change) []Finding {
	if c.New == nil {
		return nil
	}
	v, _ := c.New["external"].(bool)
	if !v {
		return nil
	}
	if old, _ := c.Old["external"].(bool); c.Op == Patch && old {
		return nil
	}
	return []Finding{{Rule: "external-exposure", Severity: Warn, Message: "external: true gives this app a public IP reachable from the internet: that is the platform owner's decision, not a default. Prefer a private path (Teleport, VPN, the tenant ingress). Since v1.7.0 external Postgres refuses plaintext sessions and external Redis needs tls.enabled; since v1.8 an external Kafka listener accepts only the SCRAM users declared in users."}}
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

// findKeys returns the paths of every key named key (maps only, any depth).
func findKeys(m map[string]any, key string) [][]string {
	var out [][]string
	var walk func(any, []string)
	walk = func(v any, path []string) {
		mm, ok := v.(map[string]any)
		if !ok {
			return
		}
		for k, child := range mm {
			p := append(append([]string{}, path...), k)
			if k == key {
				out = append(out, p)
			}
			walk(child, p)
		}
	}
	walk(m, nil)
	return out
}

func parseQuantity(s string) (float64, error) {
	units := []struct {
		suf string
		mul float64
	}{{"Ti", 1 << 40}, {"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10}, {"T", 1e12}, {"G", 1e9}, {"M", 1e6}, {"k", 1e3}}
	for _, u := range units {
		if strings.HasSuffix(s, u.suf) {
			var v float64
			_, err := fmt.Sscanf(strings.TrimSuffix(s, u.suf), "%g", &v)
			return v * u.mul, err
		}
	}
	var v float64
	_, err := fmt.Sscanf(s, "%g", &v)
	return v, err
}
