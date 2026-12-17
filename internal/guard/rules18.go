package guard

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Rules added in v0.6.0 for Cozystack v1.8 (release notes v1.7.0 - v1.8.0, chart values of v1.8.0) and from our own operations.

// SilenceHint is appended to the note about DRBD alerts: how to silence them on this site. A site can replace it with its
// own command (flag --silence-hint).
var SilenceHint = "kubectl -n tenant-root exec vmalertmanager-alertmanager-0 -c alertmanager -- amtool --alertmanager.url=http://localhost:9093 " +
	"silence add 'alertname=~\"(?i)drbd.*\"' --duration=10m --comment='<what you are doing>'"

// volumeKinds create persistent volumes together with the app (and delete them with it).
var volumeKinds = map[string]bool{
	"Postgres": true, "MariaDB": true, "ClickHouse": true, "Redis": true, "Valkey": true, "Kafka": true, "RabbitMQ": true, "NATS": true,
	"MongoDB": true, "OpenSearch": true, "FoundationDB": true, "Etcd": true, "Qdrant": true, "OpenBAO": true, "Harbor": true,
	"VMDisk": true, "Kubernetes": true, "KubernetesNodes": true, "SeaweedFS": true, "Monitoring": true,
}

// replicatedVolumeAlerts: the platform DRBD alert rules have no "for:", so they fire for every replicated volume that is
// created, resized into a new replica or removed. Tell the human before, with the silence command.
func replicatedVolumeAlerts(c Change) []Finding {
	if !volumeKinds[c.Kind] {
		return nil
	}
	spec, verb := c.New, "creates"
	switch c.Op {
	case Delete:
		spec, verb = c.Old, "removes"
	case Patch:
		o, ok1 := num(c.Old["replicas"])
		n, ok2 := num(c.New["replicas"])
		if !ok1 || !ok2 || n == o {
			return nil
		}
		verb = "adds or removes"
	}
	named, replicated := false, false
	for _, p := range findKeys(spec, "storageClass") {
		v, _ := dig(spec, p...).(string)
		if v != "" {
			named = true
		}
		if v == "" || !strings.HasPrefix(v, "local") {
			replicated = true
		}
	}
	if named && !replicated {
		return nil // only node-local classes: no DRBD resource is involved
	}
	return []Finding{{Rule: "replicated-volume-alerts", Severity: Info, Message: "this " + verb + " replicated (DRBD) volumes: the platform DRBD alerts have no `for:` and fire for every volume that appears or disappears. Silence them for about 10 minutes first and let the silence expire after the checks, e.g.: " + SilenceHint}}
}

// memoryWithoutUnit: a memory value without a unit is bytes ("8" meant as 8Gi gave pods an 8 byte limit); v1.8 refuses
// anything below 1Mi at render time, older versions rendered it.
func memoryWithoutUnit(c Change) []Finding {
	if c.New == nil {
		return nil
	}
	var f []Finding
	for _, p := range findKeys(c.New, "memory") {
		if p[0] == "resourceQuotas" {
			continue
		}
		v := dig(c.New, p...)
		if c.Op == Patch && reflect.DeepEqual(v, dig(c.Old, p...)) {
			continue
		}
		var bytes float64
		switch x := v.(type) {
		case string:
			if x == "" {
				continue
			}
			b, err := parseQuantity(x)
			if err != nil {
				continue
			}
			bytes = b
		default:
			b, ok := num(v)
			if !ok {
				continue
			}
			bytes = b
		}
		if bytes < 1<<20 {
			f = append(f, Finding{Rule: "memory-needs-unit", Severity: Block, Message: fmt.Sprintf("%s=%v is below 1Mi: a number without a unit is read as bytes. Write the unit (e.g. 2Gi). Cozystack v1.8 refuses the release; older versions gave the pods that tiny limit.", strings.Join(p, "."), v)})
		}
	}
	return f
}

// postgresCreateRole: users.<name>.createRole=true is not supported since v1.8 (users are CloudNativePG managed roles): the
// chart refuses to render and the release stays on its previous chart version.
func postgresCreateRole(c Change) []Finding {
	if c.Kind != "Postgres" || c.New == nil {
		return nil
	}
	users, _ := c.New["users"].(map[string]any)
	var bad []string
	for name, u := range users {
		if um, _ := u.(map[string]any); um != nil && um["createRole"] == true {
			if ou, _ := dig(c.Old, "users", name).(map[string]any); c.Op == Patch && ou != nil && ou["createRole"] == true {
				continue // already there: not introduced by this patch (set it to false, see the message of the alert)
			}
			bad = append(bad, name)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return []Finding{{Rule: "postgres-no-createrole", Severity: Block, Message: fmt.Sprintf("users %s set createRole: true: not supported since v1.8 (the chart refuses to render, upgrades of the release fail and the alert CredentialsMigrationIncomplete fires). Grant roles through databases.<db>.roles instead.", strings.Join(bad, ", "))}}
}

// downgradeKinds cannot go back to an older version in place: the data format or cluster metadata is not backward compatible.
var downgradeKinds = map[string]string{
	"ClickHouse": "ClickHouse cannot read data written by a newer server and Keeper snapshots are not backward compatible",
	"Kafka":      "once the KRaft metadata is at a version, Strimzi refuses an in-place downgrade and the Kafka resource stays NotReady",
	"Postgres":   "a PostgreSQL data directory cannot be opened by an older major",
	"Kubernetes": "a control plane downgrade is not supported",
	"MongoDB":    "the data format (featureCompatibilityVersion) does not go back",
}

// versionDowngrade blocks lowering the version of an app that cannot be downgraded in place.
func versionDowngrade(c Change) []Finding {
	why, ok := downgradeKinds[c.Kind]
	if !ok || c.Op != Patch {
		return nil
	}
	o, _ := c.Old["version"].(string)
	n, _ := c.New["version"].(string)
	if o == "" || n == "" || o == n || compareVersions(n, o) >= 0 {
		return nil
	}
	return []Finding{{Rule: "no-version-downgrade", Severity: Block, Message: fmt.Sprintf("version %s -> %s is a downgrade: %s. Restore a backup into a new instance of the older version instead.", o, n, why)}}
}

// compareVersions compares "v25.8" / "v1.33" / "v18" numerically; unknown shapes compare as equal (0).
func compareVersions(a, b string) int {
	pa, oka := versionParts(a)
	pb, okb := versionParts(b)
	if !oka || !okb {
		return 0
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// poolRollFields change the content-hashed machine or Talos config template of a worker pool: every worker is replaced.
var poolRollFields = []string{"instanceType", "resources", "diskSize", "gpus", "talos", "osImage", "version", "network", "routeTable",
	"kernelModules", "kubelet", "podCpuLimit", "podCpuRequest", "logSerialConsole"}

// kubernetesNodesPool: worker pools are their own kind (KubernetesNodes) since the worker pool split; v1.8 removed the last
// leftovers from Kubernetes. Naming, immutable linkage and which changes replace every worker.
func kubernetesNodesPool(c Change) []Finding {
	if c.Kind != "KubernetesNodes" || c.New == nil {
		return nil
	}
	var f []Finding
	cluster, _ := c.New["cluster"].(string)
	if c.Op == Create {
		switch {
		case cluster == "":
			f = append(f, Finding{Rule: "kubernetes-nodes-naming", Severity: Block, Message: "cluster is required: the name of the parent Kubernetes app in the same namespace (it cannot be changed later)."})
		case !strings.HasPrefix(c.Name, cluster+"-") || len(c.Name) <= len(cluster)+1:
			f = append(f, Finding{Rule: "kubernetes-nodes-naming", Severity: Block, Message: fmt.Sprintf("a KubernetesNodes pool of cluster %q must be named %s-<pool>, not %q: its objects are wired to kubernetes-%s by that name.", cluster, cluster, c.Name, cluster)})
		}
		if n, ok := num(c.New["maxReplicas"]); ok && n > 0 {
			f = append(f, Finding{Rule: "kubernetes-nodes-capacity", Severity: Info, Message: fmt.Sprintf("the pool may grow to maxReplicas=%v worker VMs: check that the parent cluster and the tenant quota have room for them (CPU, memory, and diskSize times the replica count of the storage class).", c.New["maxReplicas"])})
		}
	}
	if c.Op == Patch {
		var rolled []string
		for _, k := range poolRollFields {
			if !reflect.DeepEqual(c.Old[k], c.New[k]) {
				rolled = append(rolled, k)
			}
		}
		if len(rolled) > 0 {
			f = append(f, Finding{Rule: "kubernetes-nodes-roll", Severity: Warn, Message: fmt.Sprintf("%s changes: every worker of the pool is replaced (the machine and Talos templates are named by a hash of their content). With maxUnavailable unset each replacement joins before an old worker is drained, so the parent needs room for one extra VM or the rollout stalls with a Pending Machine; pods are evicted and data that lives only on a worker's local disk is lost. Put all such changes into one patch, silence the alerts and pick a window.", strings.Join(rolled, ", "))})
		}
		if o, ok1 := num(c.Old["maxReplicas"]); ok1 && o > 0 {
			if n, ok2 := num(c.New["maxReplicas"]); ok2 && n == 0 {
				f = append(f, Finding{Rule: "kubernetes-nodes-pause", Severity: Warn, Message: "maxReplicas 0 pauses the pool: all its workers are scaled down to zero and their pods are evicted."})
			}
		}
	}
	if sys, _ := dig(c.New, "talos", "sysctls").(map[string]any); len(sys) > 0 && !reflect.DeepEqual(sys, dig(c.Old, "talos", "sysctls")) {
		names := make([]string, 0, len(sys))
		for k, v := range sys {
			if _, isString := v.(string); !isString {
				f = append(f, Finding{Rule: "kubernetes-nodes-sysctls", Severity: Block, Message: fmt.Sprintf("talos.sysctls.%s must be a string: quote the number (%q).", k, fmt.Sprint(v))})
			}
			names = append(names, k)
		}
		sort.Strings(names)
		f = append(f, Finding{Rule: "kubernetes-nodes-sysctls", Severity: Warn, Message: fmt.Sprintf("talos.sysctls sets %s on the workers' guest kernel: a wrong value can weaken isolation between pods or stop workers from booting, and nothing validates it against the Talos release. Try it on a one-node pool first. (user.max_user_namespaces is what rootless builds and gVisor need.)", strings.Join(names, ", "))})
	}
	return f
}

// openbaoSeal: v1.7.0 added auto-unseal with OpenBAO's static seal. The key Secret is made by a cluster administrator and is
// never generated or rotated by the chart; changing the seal type is a seal migration.
func openbaoSeal(c Change) []Finding {
	if c.Kind != "OpenBAO" || c.New == nil {
		return nil
	}
	var f []Finding
	typ, _ := dig(c.New, "seal", "type").(string)
	oldTyp, _ := dig(c.Old, "seal", "type").(string)
	if typ == "" {
		typ = "shamir"
	}
	if oldTyp == "" {
		oldTyp = "shamir"
	}
	if c.Op == Patch && typ != oldTyp {
		if ok, _ := dig(c.New, "seal", "allowMigration").(bool); !ok {
			f = append(f, Finding{Rule: "openbao-seal-migration", Severity: Block, Message: fmt.Sprintf("seal.type %s -> %s on an existing instance is a seal migration: the chart refuses it unless seal.allowMigration is true. Take a snapshot of the data first; set allowMigration only while running `bao operator unseal -migrate`, then remove it.", oldTyp, typ)})
		} else {
			f = append(f, Finding{Rule: "openbao-seal-migration", Severity: Warn, Message: fmt.Sprintf("seal.type %s -> %s with allowMigration: run `bao operator unseal -migrate` with the old unseal keys on every replica, check the instance is unsealed, then remove seal.allowMigration. Keep the old key shares until the migration is proven.", oldTyp, typ)})
		}
	}
	if typ == "static" {
		secret, _ := dig(c.New, "seal", "secretName").(string)
		keyID, _ := dig(c.New, "seal", "keyId").(string)
		if secret == "" || keyID == "" {
			f = append(f, Finding{Rule: "openbao-static-seal", Severity: Block, Message: "seal.type static needs seal.secretName and seal.keyId."})
		} else if c.Op == Create || !reflect.DeepEqual(c.Old["seal"], c.New["seal"]) {
			f = append(f, Finding{Rule: "openbao-static-seal", Severity: Warn, Message: fmt.Sprintf("auto-unseal reads a 32-byte key from Secret %q (key `key`) in the tenant namespace. A cluster administrator must create it BEFORE this write (tenant roles cannot create Secrets); the chart never generates or rotates it. Whoever can read that Secret can unseal the data, and losing it loses the data: keep a copy outside the cluster. Change keyId whenever the key material changes (rotation: previousSecretName + previousKeyId).", secret)})
		}
	} else if c.Op == Create {
		f = append(f, Finding{Rule: "openbao-shamir-manual-unseal", Severity: Warn, Message: "seal.type shamir (the default): the instance starts sealed after every pod restart (node drain, upgrade, eviction) and serves nothing until an operator unseals each replica. Plan who unseals and how they are alerted, or use seal.type static (v1.7.0+)."})
	}
	return f
}

// kafkaExternalUsers: since v1.8 the external listener (9094) accepts only SCRAM-SHA-512 users declared in users.
func kafkaExternalUsers(c Change) []Finding {
	if c.Kind != "Kafka" || c.New == nil {
		return nil
	}
	if ext, _ := c.New["external"].(bool); !ext {
		return nil
	}
	if users, _ := c.New["users"].(map[string]any); len(users) > 0 {
		return nil
	}
	return []Finding{{Rule: "kafka-external-needs-users", Severity: Warn, Message: "external: true without users: since v1.8 the external listener (port 9094) accepts only SCRAM-SHA-512 clients declared in users, so no external client can connect. Declare users; each gets the name <release>.<user> and a generated password in the Secret of the same name."}}
}

// bucketPublicRead: publicRead (v1.8) serves every object of the bucket to anyone who knows the URL.
func bucketPublicRead(c Change) []Finding {
	if c.Kind != "Bucket" || c.New == nil {
		return nil
	}
	if v, _ := c.New["publicRead"].(bool); !v {
		return nil
	}
	if old, _ := c.Old["publicRead"].(bool); c.Op == Patch && old {
		return nil
	}
	return []Finding{{Rule: "bucket-public-read", Severity: Warn, Message: "publicRead: true serves every object of this bucket without credentials at <endpoint>/<bucket>/<key> (anonymous callers cannot list or write). That is publishing data: the platform owner decides it; never for backups or anything with personal data."}}
}

// vmInstanceDisksAndCloudInit: disks[0] is always the boot disk; cloud-init runs once per instance.
func vmInstanceDisksAndCloudInit(c Change) []Finding {
	if c.Kind != "VMInstance" || c.Op != Patch {
		return nil
	}
	var f []Finding
	od, _ := c.Old["disks"].([]any)
	nd, _ := c.New["disks"].([]any)
	if len(od) > 0 && len(nd) > 0 && !reflect.DeepEqual(diskName(od[0]), diskName(nd[0])) {
		f = append(f, Finding{Rule: "vm-boot-disk-first", Severity: Block, Message: fmt.Sprintf("disks[0] changes %v -> %v: the first disk is always the boot disk, so the VM would boot from another disk. Append new disks at the end and never reorder the list (a merge patch replaces the whole list: send all disks in their current order).", diskName(od[0]), diskName(nd[0]))})
	}
	if len(nd) < len(od) {
		f = append(f, Finding{Rule: "vm-disk-detached", Severity: Warn, Message: fmt.Sprintf("disks shrinks from %d to %d entries: a merge patch replaces the whole list, so the missing disks are detached from the VM (the VMDisk objects and their data stay).", len(od), len(nd))})
	}
	if !reflect.DeepEqual(c.Old["cloudInitSeed"], c.New["cloudInitSeed"]) {
		f = append(f, Finding{Rule: "vm-cloud-init-seed", Severity: Warn, Message: "cloudInitSeed changes: the guest sees a new instance and cloud-init runs everything again after the next restart (users, packages, enrolment commands such as VPN joins). Change it only on purpose."})
	}
	if !reflect.DeepEqual(c.Old["cloudInit"], c.New["cloudInit"]) {
		f = append(f, Finding{Rule: "vm-cloud-init", Severity: Warn, Message: "cloudInit changes: it is applied only when cloud-init runs again (new instance or a changed cloudInitSeed), and it is stored in plain text that every tenant viewer and every backup can read. Keep long-lived secrets out of it."})
	}
	return f
}

func diskName(d any) any {
	if m, ok := d.(map[string]any); ok {
		return m["name"]
	}
	return d
}

// vmDiskSource: the source of a disk is only read when the disk is created.
func vmDiskSource(c Change) []Finding {
	if c.Kind != "VMDisk" || c.Op != Patch || reflect.DeepEqual(c.Old["source"], c.New["source"]) {
		return nil
	}
	return []Finding{{Rule: "vm-disk-source-immutable", Severity: Block, Message: "source changes on an existing disk: the source is used once, when the disk is created. Create a new VMDisk from the other source instead."}}
}

// hostUnderTenantApex: the platform's hostname admission policy accepts Ingress/HTTPRoute hosts only under the tenant's own
// apex or outside the platform domain; a name in the parent's domain is rejected and the Helm release fails at the Ingress.
func hostUnderTenantApex(c Change) []Finding {
	if c.New == nil || c.TenantHost == "" {
		return nil
	}
	type hv struct{ path, host string }
	var hosts []hv
	if h, _ := c.New["host"].(string); h != "" && h != asString(c.Old["host"]) {
		hosts = append(hosts, hv{"host", h})
	}
	if c.Kind == "Kubernetes" {
		old := map[string]bool{}
		oh, _ := dig(c.Old, "addons", "ingressNginx", "hosts").([]any)
		for _, h := range oh {
			old[asString(h)] = true
		}
		nh, _ := dig(c.New, "addons", "ingressNginx", "hosts").([]any)
		for _, h := range nh {
			if s := asString(h); s != "" && !old[s] {
				hosts = append(hosts, hv{"addons.ingressNginx.hosts", s})
			}
		}
	}
	var f []Finding
	for _, h := range hosts {
		name := strings.TrimPrefix(h.host, "*.")
		if name == c.TenantHost || strings.HasSuffix(name, "."+c.TenantHost) {
			continue
		}
		f = append(f, Finding{Rule: "host-under-tenant-apex", Severity: Warn, Message: fmt.Sprintf("%s %q is not under this tenant's apex %q. The hostname admission policy accepts only names under the tenant's own apex or completely outside the platform domain: a name in the parent's domain is rejected and the release fails at its Ingress. A name outside the platform also needs its own DNS record and certificate path.", h.path, h.host, c.TenantHost)})
	}
	return f
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// harborPublicIngress: Harbor always renders a public Ingress with a Let's Encrypt certificate, even without `external`.
func harborPublicIngress(c Change) []Finding {
	if c.Kind != "Harbor" || c.Op != Create {
		return nil
	}
	return []Finding{{Rule: "harbor-public-ingress", Severity: Warn, Message: "Harbor is always published on a public HTTPS hostname through the tenant ingress (there is no private mode): use managementWhitelist where it fits, strong admin credentials and robot accounts. Its database is not covered by the default backup class; keep pushed layers under ~200 MB if the registry sits on SeaweedFS S3."}}
}
