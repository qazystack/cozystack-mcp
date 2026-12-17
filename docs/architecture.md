# Architecture

cozystack-mcp is one static Go binary. It speaks MCP to a client (stdio or streamable HTTP) and plain Kubernetes API to
one Cozystack cluster. It stores nothing.

```
 MCP client (assistant + person)
        │  stdio or streamable HTTP
        ▼
 cmd/cozystack-mcp      flags, transport, one server per identity
        │
 internal/tools         MCP tools, toolsets, plan → gate → write
        │         ╲
 internal/guard    internal/plan      rules on a Change │ merge patch, diff, confirmation tokens
        │
 internal/cozy          Kubernetes client: kinds, apps, workloads, pods, schema checks, explained errors
        │
        ▼
 Kubernetes API of a Cozystack cluster (cozystack-api behind the aggregation layer)
```

## Packages

| Package | Responsibility |
|---|---|
| `cmd/cozystack-mcp` | Flags and environment, `--check`, transport (stdio or HTTP), server instructions. In HTTP passthrough mode it builds one client per request from the caller's Bearer token. |
| `internal/cozy` | Everything that talks to the cluster. Discovers kinds from `ApplicationDefinition`s, reads and writes `apps.cozystack.io` objects through the dynamic client, reads `WorkloadMonitor`s, pods and log tails, validates specs against the kind's schema, and turns client errors into explained ones. |
| `internal/plan` | Pure functions: RFC 7386 merge patch, a leaf-level diff, and the HMAC confirmation tokens. No I/O. |
| `internal/guard` | Pure functions: the guard rules. Input is a `Change`, output is a list of findings. No I/O. |
| `internal/tools` | The MCP tools. Wires the three packages together and owns the order of checks. |

`internal/plan` and `internal/guard` have no Kubernetes dependency on purpose: they are the parts most worth reusing
elsewhere, and they can be tested without a cluster.

## Generic over application kinds

Nothing in the tools knows a kind by name. `list_app_kinds` reads the cluster's `ApplicationDefinition`s; every other
tool resolves the kind (by kind, plural or singular, case-insensitive) and addresses
`apps.cozystack.io/v1alpha1/<plural>`. A kind added by a newer Cozystack, or by an external app package, works without a
release. Only guard rules name kinds, because the traps are specific to them.

## How a plan is made

`plan_patch_app`, as an example:

1. Resolve the kind. `GET` the live object.
2. Normalise the live spec through JSON and apply the patch in memory (RFC 7386).
3. Diff old against new, leaf by leaf. An empty diff ends the plan ("the patch changes nothing").
4. Run the guard rules on the `Change` (operation, kind, name, old spec, new spec, tenant DNS apex).
5. Check the new spec against the kind's `openAPISchema`: validation after defaults, immutable fields, unknown fields.
6. If nothing blocks, issue a confirmation token over cluster, operation, namespace, kind, name, `resourceVersion`,
   caller and a hash of the patch.

No step sends the patch to the cluster. There is no server-side dry-run anywhere in the code; see
[the dry-run trap](../README.md#the-dry-run-trap).

## How a write is made

`patch_app` takes the same inputs plus the token:

1. Run the whole plan again from the live object.
2. Refuse if the plan has an error or a blocking finding.
3. Verify the token against the plan just computed. If the object, the patch, the cluster or the caller differs from
   what was planned, the HMAC does not match.
4. If the plan requires a backup, look up the named BackupJob and check that it belongs to this app, has Succeeded and
   is newer than 6 hours.
5. Send a JSON merge patch that contains `metadata.resourceVersion` and only the planned spec fields, with the field
   manager `cozystack-mcp`.

Step 5 can still lose a race: if the object changes between steps 1 and 5, the API server answers `409 Conflict` and
nothing is written. Deletes use a `resourceVersion` precondition for the same reason.

## Identity

| Mode | Identity of a request |
|---|---|
| stdio | The kubeconfig user (or the in-cluster ServiceAccount) of the process. Optional impersonation with `--as`. |
| HTTP, `--auth=passthrough` | The Bearer token of the HTTP request. The server keeps only the API address and CA from its kubeconfig (`rest.AnonymousClientConfig`). Confirmation tokens are bound to a hash of the caller's token. |
| HTTP, `--auth=server` | The kubeconfig user for every caller. For trusted single-user setups. |

The server never caches a caller's token and never logs it.

## Readiness

An application's `Ready` condition reflects its Helm release. Whether the pods run is reported by Cozystack's
`WorkloadMonitor`s, which carry the labels `apps.cozystack.io/application.kind` and `.name`. `operational` in `list_apps`
and `get_app` is the conjunction of those monitors; `inspect_app` follows the monitors' selectors to the pods.

## Testing

Unit tests use the fake dynamic and typed clients from client-go. `internal/tools/testdata/appdefs-v1.8.0.json` holds
the 29 `ApplicationDefinition`s of Cozystack v1.8.0 (kinds and schemas only), so the schema-driven checks are tested
against real schemas. There are no tests against a live cluster in CI.
