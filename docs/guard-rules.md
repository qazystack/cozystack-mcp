# Guard rules

Every `plan_*` call builds a `Change` (operation, kind, name, the live spec and the spec after the write) and passes it
through the rules below. The write tools compute the same plan again before they act, so a rule cannot be skipped by
calling a write tool directly.

Each rule exists because the change it catches looks harmless in a manifest and is not. Most were found while operating
Cozystack v1.6 – v1.8 tenants; the rest come from Cozystack release notes and chart sources. The version named with a
rule is where the behaviour was seen or where it changed. If a rule is wrong for your version, please
[open an issue](../CONTRIBUTING.md#proposing-or-changing-a-guard-rule).

## Severities

| Severity | Effect |
|---|---|
| `block` | The plan has no confirmation token and the write tool refuses. There is no override flag. |
| `requires` | The write is allowed only with evidence that the tool checks itself. |
| `warn` | Shown in the plan; the person who approves the plan accepts it. |
| `info` | An operational note that carries no risk to data. |

## Checks from the cluster's own schema

These three use the `openAPISchema` of the kind's `ApplicationDefinition` on the cluster the server talks to. They follow
the installed Cozystack version without a code change.

| Rule | Severity | When | Why |
|---|---|---|---|
| `schema` | block | The spec after the write (with schema defaults applied, as the API server applies them) does not validate. | The API server or the chart would refuse it later, after a person already approved the plan. Catching it in the plan keeps the approval meaningful. If the schema itself cannot be compiled the finding is a `warn`. |
| `immutable-field` | block | A patch changes a field whose schema carries the validation rule `self == oldSelf` (how Cozystack publishes its `@immutable` parameters). | The API server refuses the change. The honest answer is "recreate the app from a backup", and the plan says so. |
| `unknown-field` | warn | The spec sets a field that a closed schema does not declare. | The API server drops or ignores unknown fields, so the write would not do what it says. The typical case is `Kubernetes.nodeGroups` or `talos` after worker pools moved to the `KubernetesNodes` kind: the patch is accepted and no worker changes. |

## Data loss

| Rule | Severity | When | Why |
|---|---|---|---|
| `postgres-removes-users-or-databases` | requires | A Postgres patch removes a key from `users` or `databases`. | The app's init job drops users and databases that are no longer in the spec (`DROP DATABASE … WITH (FORCE)`). Removing a line is deleting the data. `patch_app` therefore wants the name of a BackupJob of this app that Succeeded less than 6 hours ago. |
| `no-volume-shrink` | block | Any `size` field gets smaller in a patch. | Persistent volumes cannot shrink. The release would fail half-way. |
| `storage-class-immutable` | block | Any `storageClass` field changes in a patch. | The class of an existing volume cannot change; the StatefulSet update fails and the release loops. |
| `storage-class-local` | warn | A create sets `storageClass` to an empty value or to a class whose name starts with `local`. | Empty means "the cluster default of the day", which on a default install is `local`: a single copy on one node, lost with the node, no live migration. And the choice is permanent (see the rule above). |
| `no-tenant-delete` | block | Deleting a Tenant. | It deletes everything inside it, sub-tenants included. That decision belongs to a person in the dashboard, not to a tool call. |
| `stateful-delete` | warn | Deleting an app that holds data (databases, buckets, disks, VMs, tenant Kubernetes, `KubernetesNodes` pools, Harbor, OpenBAO…). | Volumes and objects go with the app. For a tenant Kubernetes cluster that is its control plane, its etcd, every worker and every PersistentVolume of the cluster. |
| `vm-disk-source-immutable` | block | A VMDisk patch changes `source`. | The source is read once, when the disk is created. A change does nothing useful and suggests the author expects a re-import. |
| `vm-boot-disk-first` | block | A VMInstance patch changes `disks[0]`. | The first disk is always the boot disk. A merge patch replaces the whole list, so a reordered list makes the VM boot from another disk. |
| `vm-disk-detached` | warn | A VMInstance patch makes `disks` shorter. | Same list semantics: a disk left out of the patch is detached. The VMDisk and its data stay. |
| `no-version-downgrade` | block | `version` goes down on ClickHouse, Kafka, Postgres, MongoDB or Kubernetes. | Their data formats or cluster metadata do not go back. The way back is a restore into a new instance of the older version. |

## Backups and secrets

| Rule | Severity | When | Why |
|---|---|---|---|
| `no-system-bucket` | block | `backup.useSystemBucket: true`. | Backups would go to the platform's shared bucket with shared credentials; on v1.6 an in-place restore from it deleted the live cluster. Use a tenant Bucket with its own credentials. |
| `db-user-password-ignored` | warn | A Postgres or MariaDB spec sets `users.<name>.password`. | The value is readable by every tenant viewer and is ignored since v1.7.0. Passwords are generated; on v1.8 Postgres passwords are minted through the credentials API. |
| `postgres-no-createrole` | block | A Postgres spec newly sets `users.<name>.createRole: true`. | Not supported since v1.8 (users are managed roles): the chart refuses to render and the release stays on its old chart version. |
| `openbao-seal-migration` | block / warn | `seal.type` changes on an existing OpenBAO. Block without `seal.allowMigration`, warn with it. | Changing the seal type is a seal migration with a manual `bao operator unseal -migrate`. The chart refuses it without the flag; with the flag the person must know the procedure. |
| `openbao-static-seal` | block / warn | `seal.type: static`. Block without `secretName` and `keyId`; warn when the seal is new or changed. | The auto-unseal key is a Secret that a cluster administrator creates beforehand. The chart never generates or rotates it; whoever reads it can unseal the data, and losing it loses the data. |
| `openbao-shamir-manual-unseal` | warn | Creating an OpenBAO with the default Shamir seal. | It starts sealed after every pod restart and serves nothing until someone unseals each replica. That needs an owner before the first node drain, not after. |
| `openbao-single-replica` | warn | OpenBAO with `replicas > 1`. | Raft HA hung at startup on v1.6 (cozystack#2793), and each replica needs its own unseal. Moving between one and several replicas later is a data migration. |
| `vm-cloud-init` | warn | A VMInstance patch changes `cloudInit`. | It applies only when cloud-init runs again, and it is stored in plain text that every tenant viewer and every backup can read. |
| `vm-cloud-init-seed` | warn | A VMInstance patch changes `cloudInitSeed`. | The guest sees a new instance and reruns everything: users, packages, enrolment commands. |

## Exposure

| Rule | Severity | When | Why |
|---|---|---|---|
| `external-exposure` | warn | `external: true` is turned on. | The app gets a public IP. That is the platform owner's decision, not a default. Since v1.7.0 external Postgres refuses plaintext and external Redis needs TLS. |
| `bucket-public-read` | warn | `publicRead: true` is turned on for a Bucket. | Every object becomes readable without credentials by anyone who knows the URL. |
| `kafka-external-needs-users` | warn | Kafka with `external: true` and no `users`. | Since v1.8 the external listener accepts only the SCRAM users declared in the spec, so nobody could connect. |
| `harbor-public-ingress` | warn | Creating a Harbor. | It is always published on a public HTTPS hostname; there is no private mode. |
| `host-under-tenant-apex` | warn | A new `host` (or a new tenant Kubernetes ingress host) is not under the tenant's DNS apex. | The platform's hostname admission policy accepts names under the tenant's own apex or completely outside the platform domain. A name in the parent's domain is rejected and the release fails at its Ingress. The apex is read from the tenant's `TenantNamespace`; without it the rule is silent. |
| `passthrough-exact-hosts` | warn | A wildcard in a tenant Kubernetes cluster's ingress hosts. | TLS passthrough at the parent matches exact names only. A wildcard is terminated at the parent with the wrong certificate. |
| `tenant-ingress-real-ip` | warn | A tenant Kubernetes cluster enables ingress-nginx without `use-forwarded-headers`. | Behind a tunnel or proxy with TLS passthrough every client appears as 127.0.0.1, which breaks rate limits, allowlists and audit trails inside the tenant cluster. |

## Availability

| Rule | Severity | When | Why |
|---|---|---|---|
| `tenant-no-resource-quotas` | block | Tenant `resourceQuotas` that bound cpu, memory or ephemeral-storage are set or changed. | The tenant chart then also renders a LimitRange with small per-container defaults (250m CPU, 128Mi memory). On v1.6 that rejected every new VM pod: no VM in the tenant could start. Prove it on a throwaway tenant of your version first. |
| `tenant-resource-quotas` | warn | Other `resourceQuotas` change. | Since v1.8 quotas that do not bound compute render no LimitRange defaults, but sub-tenants are held to the quota too. |
| `postgres-restart-window` | warn | A Postgres patch changes `resources`, `resourcesPreset`, `replicas`, `quorum` or `postgresql`. | The pods restart and the primary restarts in place without a switchover: about 3 minutes not ready on v1.6, longer for the apps that depend on it. |
| `version-change-is-migration` | warn | `version` changes on a managed app. | A Postgres major is a new instance plus dump and restore; a Kubernetes version rolls the control plane and then every pool. It is a migration to plan, not an update to apply. |
| `kubernetes-nodes-roll` | warn | A `KubernetesNodes` patch changes a field that is part of the machine or Talos template (instance type, disk, Talos settings, OS image, version, network, kubelet…). | Templates are named by a hash of their content, so every worker of the pool is replaced. The parent needs room for one extra VM, pods are evicted, and data on a worker's local disk is lost. |
| `kubernetes-nodes-pause` | warn | `maxReplicas` goes to 0. | The pool is scaled to zero and its pods are evicted. |
| `kubernetes-nodes-naming` | block | Creating a `KubernetesNodes` without `cluster`, or with a name that is not `<cluster>-<pool>`. | The pool's objects are wired to the parent cluster by that name, and neither can be changed later. |
| `kubernetes-nodes-sysctls` | block / warn | `talos.sysctls` is set or changed. Block when a value is not a string; warn otherwise. | Unquoted numbers fail at render. A wrong sysctl can weaken isolation between pods or stop workers from booting, and nothing validates it against the Talos release. |
| `kubernetes-nodes-capacity` | info | Creating a pool with `maxReplicas > 0`. | A reminder to check that the parent and the tenant quota have room for the pool at its maximum. |
| `memory-needs-unit` | block | A `memory` value below 1Mi is set or changed. | A number without a unit is bytes: `memory: 8` meant as 8Gi gives the pods an 8-byte limit. v1.8 refuses the release; older versions rendered it. |
| `dedicated-cpu-instance-type` | warn | An `instanceType` starting with `n1.` or `cx1.`. | These need nodes prepared with dedicated CPUs and hugepages. On other clusters the VM stays unschedulable. |
| `harbor-explicit-storage-class` | block | Creating a Harbor with an empty `storageClass`. | On v1.6 the trivy StatefulSet was rendered without a class; the next upgrade injected the live one, hit "StatefulSet spec is immutable" and looped between upgrade and rollback. |
| `postgres-no-system-databases` | block | `databases` contains `postgres`, `template0` or `template1`. | The init job fails on them at every upgrade (v1.6); v1.7.1 refuses the release. |

## Application traps

| Rule | Severity | When | Why |
|---|---|---|---|
| `bucket-users-after-ready` | warn | Creating a Bucket together with `users`. | Before v1.7.1 the access request could race the bucket and the generated keys were rejected by S3. Create the bucket, wait for Ready, then add users. |
| `mariadb-use-primary-service` | warn | Creating a MariaDB. | The plain `mariadb-<name>` Service also routes to the read-only replica; writers must use `mariadb-<name>-primary` or they fail mid-transaction. |
| `clickhouse-version` | warn | Creating a ClickHouse on the default `v24.9`. | Several current consumers need ClickHouse 25.x, and the version can only be raised later, never lowered. Choose it on purpose. |
| `replicated-volume-alerts` | info | Creating or deleting an app with replicated volumes, or changing its `replicas`. | The platform's DRBD alert rules fire for every volume that appears or disappears. The note carries a command to silence them for a few minutes; replace it with your site's command with `--silence-hint`. |

## Adding a rule

A rule is a function `func(Change) []Finding` in [`internal/guard`](../internal/guard), added to the `rules` list, with
a test. Its message has to say what happens, on which version it was seen, and what to do instead. See
[CONTRIBUTING.md](../CONTRIBUTING.md#proposing-or-changing-a-guard-rule).
