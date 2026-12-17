# cozystack-mcp

An [MCP](https://modelcontextprotocol.io) server for [Cozystack](https://cozystack.io). An AI assistant can read the
platform, plan a change and show it to a person. It writes only what that person approved, and only if the server was
started with writes enabled.

> **Unofficial.** This is a community project. It is not part of Cozystack and not maintained by the Cozystack team.
> See [Relation to upstream](#relation-to-upstream).

- [Why](#why)
- [Safety model](#safety-model)
- [Install](#install)
- [Quick start](#quick-start)
- [Tools](#tools)
- [Configuration](#configuration)
- [Guard rules](#guard-rules)
- [Examples](#examples)
- [Limits](#limits)
- [Compatibility](#compatibility)
- [Roadmap](#roadmap)
- [Relation to upstream](#relation-to-upstream)

## Why

Cozystack applications (Postgres, virtual machines, tenant Kubernetes clusters, buckets and so on) live behind the
aggregated API `apps.cozystack.io`. Each kind is described by an `ApplicationDefinition` with an OpenAPI schema. One
generic set of tools therefore covers every application kind a cluster offers, including kinds added later.

The hard part is not the API. A managed platform has sharp edges that look harmless in a manifest: removing a line from
a Postgres spec drops a database, an empty `storageClass` pins data to one node for good, a tenant quota can stop every
VM from starting. People learn these once, usually in production. This server encodes them as
[guard rules](docs/guard-rules.md) that run on every planned change, so an assistant does not have to learn them the
same way.

## Safety model

Three levels, each stricter than the one before.

| Level | What happens | What it needs |
|---|---|---|
| **Read** | List kinds and apps; read specs, conditions, events, workloads, pods, log tails and backup jobs. | Always on. Limited by the Kubernetes RBAC of the identity in use. |
| **Plan** | `plan_*` computes the change **on the client**: the diff, the guard findings and the schema check. Nothing is sent to the cluster as a write, not even a dry-run. | Always on (toolset `plan`). |
| **Write** | `create_app`, `patch_app` and `delete_app` apply exactly one planned change. | The server started with `--allow-writes`, **and** the confirmation token of the plan a person approved. |

Details:

- **The caller's identity, the caller's rights.** The server has no privileges of its own. Over stdio it uses the
  kubeconfig of whoever runs it. Over HTTP (`--auth=passthrough`, the default) it uses the Bearer token of each request
  and drops every credential from its own kubeconfig. Tenant RBAC applies as usual.
- **Read-only by default.** Without `--allow-writes` the write tools are not registered at all.
- **Confirmation tokens.** A plan that nothing blocks returns a token: an HMAC over the cluster, the operation, the
  object, its `resourceVersion`, the exact payload and (over HTTP) the caller. It is valid for 10 minutes. A different
  patch, a changed object, another cluster, another caller or a server restart makes it invalid. The write tool computes
  the plan again and refuses if a guard rule blocks it.
- **Preconditions on every write.** Patches are targeted JSON merge patches that carry the planned `resourceVersion`;
  deletes carry it as a precondition. If the object changed after the plan, the API server refuses the write.
- **Blocks cannot be overridden** through the tools. A blocked change needs a person to do it another way, on purpose.

What the token does and does not prove is spelled out in the [threat model](docs/threat-model.md). In short: it proves
that the write is the change that was planned. That a person really read the plan depends on your MCP client asking
before it runs a write tool. Keep that prompt on.

### The dry-run trap

On Cozystack v1.6 the aggregated API server ignored the dry-run flag for `apps.cozystack.io` objects.
`kubectl diff` and `kubectl apply --dry-run=server` were real writes: the object changed and Flux upgraded the Helm
release. A "diff" could grow a disk (which cannot be undone) or overwrite a VM's cloud-init.

It was fixed upstream in [cozystack/cozystack#3937](https://github.com/cozystack/cozystack/pull/3937) (released in
v1.7.0 and backported to the 1.6 line). This server still never sends a manifest to the cluster in order to preview it.
A plan is the live spec, fetched with a plain `GET`, merged with the patch in memory and diffed locally. That is safe on
every version, including clusters that have not been upgraded.

## Install

Release binaries for Linux, macOS and Windows (amd64 and arm64), with checksums and SBOMs, are attached to each
[release](https://github.com/qazystack/cozystack-mcp/releases):

```sh
tar xzf cozystack-mcp_*_linux_amd64.tar.gz
sha256sum --check --ignore-missing checksums.txt
install -m 0755 cozystack-mcp ~/.local/bin/
```

`checksums.txt` is signed with [cosign](https://docs.sigstore.dev/) (keyless, by the release workflow):

```sh
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/qazystack/cozystack-mcp/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

With Go 1.27 or newer:

```sh
go install github.com/qazystack/cozystack-mcp/cmd/cozystack-mcp@latest
```

From source:

```sh
git clone https://github.com/qazystack/cozystack-mcp && cd cozystack-mcp
make build          # bin/cozystack-mcp
```

## Quick start

Check the access first. `--check` connects, prints who the API server says you are and what works, and exits with 1 if
something is wrong:

```sh
cozystack-mcp --kubeconfig ~/.kube/config --namespace tenant-example --check
```

### Claude Code

```sh
# read and plan only (the default)
claude mcp add cozystack -- cozystack-mcp --namespace tenant-example

# an on-call agent that can diagnose and see backups, but has no plan or write tools
claude mcp add cozystack-oncall -- cozystack-mcp --namespace tenant-example --toolsets apps,inspect,backups

# writes enabled: every write still needs a plan and its confirmation token
claude mcp add cozystack-rw -- cozystack-mcp --namespace tenant-example --allow-writes
```

### Other MCP clients (stdio)

Any client that starts a stdio server from a JSON config (Claude Desktop, Cursor, VS Code, Zed and others) takes the same
command. The key names differ slightly between clients; the usual shape is:

```json
{
  "mcpServers": {
    "cozystack": {
      "command": "cozystack-mcp",
      "args": ["--toolsets", "apps,inspect,backups,plan"],
      "env": {
        "COZYSTACK_MCP_KUBECONFIG": "/home/me/.kube/example.conf",
        "COZYSTACK_MCP_NAMESPACE": "tenant-example",
        "COZYSTACK_MCP_CLUSTER_NAME": "example"
      }
    }
  }
}
```

### Streamable HTTP

```sh
# every caller sends its own Bearer token; only the API address and CA come from this kubeconfig
cozystack-mcp --http 127.0.0.1:8090 --kubeconfig ~/.kube/cluster-ca-only.conf

# a trusted single-user setup that uses the kubeconfig's own identity for every caller
cozystack-mcp --http 127.0.0.1:8090 --auth server
```

The listener speaks plain HTTP. Bind it to localhost or put it behind a proxy that terminates TLS; never expose it as it
is.

## Tools

| Toolset | Tool | What it does |
|---|---|---|
| `apps` | `cluster_info` | Which cluster this instance talks to and as whom, the tenant's DNS apex, whether writes are on, and `problems` with the fix. Never returns a credential. |
| `apps` | `list_app_kinds` | Application kinds the cluster offers. |
| `apps` | `describe_app_kind` | The JSON schema of a kind's spec: fields, types, defaults, descriptions. |
| `apps` | `list_apps` | Applications of a kind in a tenant namespace, with `Ready` and `operational`. |
| `apps` | `get_app` | One application: spec, conditions, `resourceVersion`, recent events, workloads. |
| `inspect` | `inspect_app` | The app's pods: phase, node, containers, images, restarts, last termination reason, requests and limits; optional log tails. |
| `backups` | `list_backup_jobs` | BackupJobs in a namespace, optionally for one app. |
| `backups` | `create_backup_job` | Start a BackupJob (additive; needs `--allow-writes`). |
| `plan` | `plan_create_app`, `plan_patch_app`, `plan_delete_app` | Diff, guard findings, schema check and a confirmation token. Nothing is written. |
| `write` | `create_app`, `patch_app`, `delete_app` | Apply exactly the planned change (need `--allow-writes` and the token). |

Two things worth knowing:

- **`Ready` is not "running".** An application's `Ready` condition only says that its Helm release installed.
  `operational` comes from Cozystack's own `WorkloadMonitor`s and says whether the pods are up.
- **Logs are untrusted data.** `inspect_app` returns at most 200 lines or 16 KiB per container and masks values that
  look like credentials (`password=`, `token:`, `Bearer …`, `user:pass@host`). The masking is a safety net, not a
  guarantee.

## Configuration

| Flag | Environment | Meaning |
|---|---|---|
| `--kubeconfig` | `COZYSTACK_MCP_KUBECONFIG` | Kubeconfig file. Default: `KUBECONFIG`, then `~/.kube/config`, then in-cluster. In HTTP passthrough mode only its API address and CA are used. |
| `--context` | `COZYSTACK_MCP_CONTEXT` | Kubeconfig context: which cluster and identity this instance uses. Default: the current context. |
| `--namespace` | `COZYSTACK_MCP_NAMESPACE` | Default tenant namespace. Default: the context's namespace. |
| `--cluster-name` | `COZYSTACK_MCP_CLUSTER_NAME` | Label of the cluster in the server instructions, `cluster_info`, plans and errors. Confirmation tokens are bound to it. Default: the kubeconfig cluster name. |
| `--toolsets` | | Comma-separated: `apps`, `inspect`, `backups`, `plan`, `write`. Default: `all`. |
| `--allow-writes` | | Register the write tools. |
| `--as`, `--as-group` | | Impersonate a user and groups for every request. |
| `--http` | | Serve streamable HTTP on this address instead of stdio. |
| `--auth` | | HTTP identity: `passthrough` (each request's Bearer token, the default) or `server` (the kubeconfig's identity). |
| `--silence-hint` | `COZYSTACK_MCP_SILENCE_HINT` | Your site's command for silencing storage alerts, shown in plans that create or delete replicated volumes. |
| `--check` | | Check the connection and identity, print JSON, exit. |
| `--version` | | Print the version and exit. |

### Several clusters

One instance serves one cluster with one identity. Register one instance per cluster and give each a name:

```sh
claude mcp add cozystack-prod -- cozystack-mcp --kubeconfig ~/.kube/prod.conf --context tenant-example --cluster-name prod
claude mcp add cozystack-lab  -- cozystack-mcp --kubeconfig ~/.kube/lab.conf --namespace tenant-dev --cluster-name lab
```

The name appears in the server instructions, in `cluster_info`, in every plan and in every error, so neither the
assistant nor the person reading a plan has to guess which cluster it is for.

### Toolsets

Give each agent only what its job needs. Write tools need both their toolset and `--allow-writes`.

| Job | Flags |
|---|---|
| Look around | `--toolsets apps` |
| On-call diagnosis | `--toolsets apps,inspect,backups` |
| Prepare changes for a person to apply by hand | `--toolsets apps,inspect,backups,plan` |
| Apply approved changes | `--allow-writes` (all toolsets) |

### Impersonation (`--as`)

`--as` and `--as-group` make every request run as another, less privileged identity, in the same way as `kubectl --as`:

```sh
cozystack-mcp --as mcp-readonly --as-group tenant-example-view --check
```

The kubeconfig identity needs the Kubernetes `impersonate` right. This is useful for trying a tenant role before its
credentials exist. It is not isolation: the kubeconfig on disk is still the stronger credential, so for regular use
issue a real least-privilege identity. `--as` cannot be combined with `--auth=passthrough`.

### Kubernetes permissions

For reads and plans, in the tenant namespace: `get` and `list` on the `apps.cozystack.io` resources, `workloadmonitors`
(`cozystack.io`), `backupjobs` (`backups.cozystack.io`), `events` and `pods`, plus `get` on `pods/log`. Cluster-wide:
`list` on `applicationdefinitions` (`cozystack.io`) and `get` on the tenant's own `tenantnamespaces`
(`core.cozystack.io`). The built-in tenant roles (`<tenant>-view`, `-use`, `-admin`) are the intended way to grant these.
Writes additionally need `create`, `patch` and `delete` on the application kinds and `create` on `backupjobs`.

### Errors

Errors say what failed and how to fix it, with the cluster, context and user:
`CREDENTIALS FAILED` (the kubeconfig's credential plugin failed before any request), `NOT AUTHENTICATED` (401),
`FORBIDDEN` (403: ask for the tenant role), `TLS FAILED` (the CA does not match: a reinstalled cluster or a wrong
address), `NOT A COZYSTACK API` (something else answers at that address), `CLUSTER UNREACHABLE` (tunnel, VPN or DNS).
Requests time out after 30 seconds.

## Guard rules

Every plan runs through the rules in [`internal/guard`](internal/guard). A finding has one of four severities:

| Severity | Effect |
|---|---|
| `block` | No token is issued. The write tool refuses. |
| `requires` | The write needs extra evidence that the tool checks (today: a recent successful BackupJob). |
| `warn` | Shown in the plan. The person who approves it decides. |
| `info` | An operational note, for example "alerts will fire". |

A few of the rules:

| Change | Finding |
|---|---|
| A Postgres patch removes an entry from `users` or `databases` (the init job drops it) | `requires` a Succeeded BackupJob of that app, newer than 6 h |
| `storageClass` changes on an existing app | `block` |
| A volume `size` shrinks | `block` |
| Tenant `resourceQuotas` that bound cpu, memory or ephemeral-storage | `block` |
| Deleting a Tenant | `block` |
| A version downgrade of ClickHouse, Kafka, Postgres, MongoDB or Kubernetes | `block` |
| `disks[0]` of a VMInstance changes (the boot disk) | `block` |
| The resulting spec does not match the kind's schema, or changes a field the schema marks immutable | `block` |
| `external: true` is turned on (public IP) | `warn` |
| A change to a `KubernetesNodes` pool that replaces every worker | `warn` |
| Deleting an app that holds data | `warn` |

The full list, with the reason behind each rule and the Cozystack version it was seen on, is in
[docs/guard-rules.md](docs/guard-rules.md). Schema checks use the `ApplicationDefinition`s of the cluster the server
talks to, so they follow the installed Cozystack version.

## Examples

Prompts and what happens. `tenant-example` and `example.org` are placeholders.

**"Why is the `orders` Postgres in tenant-example not working?"**
The assistant calls `get_app` (it sees `Ready=True`, `operational=false`), then `inspect_app` with `logs: true`, and
reports that the `postgres` container was `OOMKilled` three times, together with its memory limit.

**"Add a database `reports` to it."**
`plan_patch_app` with the patch `{"databases": {"reports": {}}}` returns:

```json
{
  "cluster": "example",
  "op": "patch",
  "kind": "Postgres",
  "namespace": "tenant-example",
  "name": "orders",
  "resourceVersion": "184467",
  "changes": ["databases.reports: (none) -> {}"],
  "blocked": false,
  "confirmationToken": "1797531000.p3J…",
  "writesEnabled": true
}
```

The assistant shows the change. After you agree, it calls `patch_app` with the same patch and the token.

**"Remove the old `legacy` database."**
The plan comes back with a `requires` finding: the Postgres init job drops databases that leave the spec. `patch_app`
refuses until a BackupJob of this app has succeeded in the last 6 hours and its name is passed as `backupJob`.

**"Move the `files` disk to the `replicated` storage class."**
Blocked: `storageClass` is immutable. The finding says to recreate the disk from a backup instead.

**"Publish the registry as `registry.example.org`."**
If the tenant's DNS apex is `tenant.example.org`, the plan warns that the hostname admission policy will reject a name
in the parent's domain and the release will fail at its Ingress.

## Limits

- It manages Cozystack **applications** (`apps.cozystack.io`) and BackupJobs. It does not install or upgrade Cozystack,
  touch nodes or storage, or edit the objects a chart renders.
- One instance, one cluster, one identity (one per caller in HTTP passthrough mode).
- Guard rules are a list of known traps, not a proof of safety. A plan without findings can still be a bad idea.
- Guard rules look at the fields the spec sets. A field that is left out and filled by a chart default is not checked
  (schema validation does apply the defaults).
- Schema validation reports the first problem only.
- There is no restore tool. A destructive in-place restore should not be one tool call away.
- No audit log of its own. Writes appear in the Kubernetes audit log under the caller's identity, with the field manager
  `cozystack-mcp`.
- The HTTP mode takes raw Kubernetes Bearer tokens. It is not an OAuth resource server yet.
- Confirmation tokens are signed with a key that lives in memory: a restart invalidates open plans, and several replicas
  behind a load balancer do not share them.

## Compatibility

| cozystack-mcp | Cozystack | Notes |
|---|---|---|
| v0.6 | v1.6 – v1.8 | Tests run against the 29 ApplicationDefinitions of v1.8.0. Worker pools are `KubernetesNodes`. |
| v0.4 – v0.5 | v1.6 – v1.7 | |
| v0.1 – v0.3 | v1.6 | |

Kinds and schemas are read from the cluster, so a newer Cozystack usually works with an older server; what lags behind
is the guard rules for new behaviour. Rule texts name the version a behaviour was seen on or changed in.

## Roadmap

- OAuth resource-server mode for HTTP (JWKS, `/.well-known/oauth-protected-resource`, as in the MCP specification)
  instead of raw Kubernetes Bearer tokens.
- Report every schema problem, not only the first.
- Run guard rules on the spec after schema defaults.
- Tenant usage against quotas; VM console links.
- A Cozystack package: a per-tenant MCP endpoint behind the platform's OIDC.
- Alignment with the upstream CLI 2.0 library when it exists (see below).

## Relation to upstream

Cozystack's own [roadmap](https://github.com/cozystack/cozystack/blob/main/ROADMAP.md) plans an MCP server built on the
shared Go library of the `cozystack` CLI 2.0. This project is not that server. It grew out of operating Cozystack
tenants with AI agents, and it exists so that the guard rules and the plan-and-confirm flow can be used and discussed
today.

If the upstream server arrives, the useful parts here (the rules, the client-side planning, the confirmation tokens) are
meant to be contributed to it or retired in its favour, whichever the Cozystack maintainers prefer. Bugs in Cozystack
itself belong in [cozystack/cozystack](https://github.com/cozystack/cozystack/issues), not here.

## Contributing, security, licence

- [CONTRIBUTING.md](CONTRIBUTING.md): how to build, test and propose a guard rule.
- [SECURITY.md](SECURITY.md): how to report a vulnerability privately.
- [docs/architecture.md](docs/architecture.md) and [docs/threat-model.md](docs/threat-model.md).
- [CHANGELOG.md](CHANGELOG.md).

Apache-2.0: see [LICENSE](LICENSE) and [NOTICE](NOTICE).
