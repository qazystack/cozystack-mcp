# Threat model

What cozystack-mcp protects, from whom, and where its protection ends. Read it before you enable writes.

## What is at stake

- The applications and data of a Cozystack tenant: databases, disks, VMs, buckets, tenant Kubernetes clusters.
- The credentials the server runs with.
- What flows back to the assistant: specs, events and log tails, which can contain secrets or hostile text.

## Actors

| Actor | Trust |
|---|---|
| The person operating the assistant | Trusted to decide. Not assumed to know every platform trap. |
| The assistant (the model) | Not trusted to decide. It can be wrong, and it can be steered by text it reads (prompt injection). |
| The MCP client | Trusted to show plans and to ask before running tools. |
| Application logs, events, spec contents | Untrusted data. |
| The Kubernetes API server and its RBAC | Trusted. It is the real security boundary. |

## What the server enforces

1. **No privilege of its own.** Every request runs as the caller (kubeconfig, impersonation or the caller's Bearer
   token). The server cannot do anything the caller's RBAC does not allow.
2. **No writes unless started with `--allow-writes`.** Without the flag the write tools are not registered, so there is
   nothing to talk the assistant into.
3. **A write is exactly a planned change.** The confirmation token is an HMAC-SHA256 over the cluster, operation,
   object, `resourceVersion`, caller and payload, valid for 10 minutes, signed with a random key that exists only in the
   process's memory. A token cannot be reused for another patch, another object, another cluster, another caller, or
   after the object changed.
4. **Guard rules run again at write time.** A `block` has no override in the tool surface.
5. **Nothing is previewed on the server.** Plans never send a manifest to the cluster.
6. **Less surface per agent.** `--toolsets` removes whole groups of tools.
7. **Bounded, masked logs.** Log tails are capped and credential-looking values are masked.

## What it does not enforce

**The token does not prove that a person approved.** The plan tool returns the token to the assistant. An assistant
that ignores its instructions, or a client that runs tools without asking, can call the write tool straight after the
plan. What the token guarantees is narrower: the write is the change that was planned and checked, on the object as it
was. The human step is supplied by the MCP client's confirmation prompt (the write tools are annotated as destructive)
and by the person keeping that prompt on. If you need the approval enforced outside the assistant's reach, do not
enable writes: use the `plan` toolset and let a person apply the change.

**Guard rules are a denylist of known traps.** They do not prove a change is safe. A rule can be out of date for your
Cozystack version, and the rules read only the fields the spec sets, not chart defaults.

**The kubeconfig on disk is the stronger credential.** An assistant with shell access to the same machine can use
`kubectl` and skip this server entirely. `--as` narrows what the server does, not what the file allows. Use a dedicated
least-privilege identity, and keep privileged kubeconfigs away from agents.

**Reads are not filtered.** Anything the identity may read can reach the assistant and its provider: specs (which can
hold cloud-init, hostnames, user names), events and logs. Masking catches common patterns only. Give agents an identity
that cannot read what they must not see; in Cozystack that means a tenant role, and never the tenant's own
kubeconfig Secret.

**Prompt injection through data.** A log line or a spec field can contain instructions aimed at the model. The server
labels logs as untrusted in the tool description, which helps and does not solve it. The
defences that hold are the structural ones: no write tools without the flag, blocks without override, and the client's
prompt.

**HTTP mode.** The listener is plain HTTP and checks only that a Bearer token is present; the Kubernetes API validates
it. Without TLS in front, tokens can be read on the network. A caller is identified by a hash of its token, so a
refreshed token is a new caller and open plans have to be made again. `--auth=server` gives every caller the server's
identity and has no authentication at all: use it on localhost only.

**No audit trail of its own.** The Kubernetes audit log records the writes under the caller's identity and the field
manager `cozystack-mcp`. Which assistant asked, and what the person saw, is known only to the MCP client.

**Availability.** There is no rate limiting. A looping assistant can issue many reads; `list_apps` costs one extra
request per application.

## Recommended setups

| Use | Setup |
|---|---|
| Diagnosis, on-call | `--toolsets apps,inspect,backups`, a `<tenant>-view` identity, no `--allow-writes`. |
| Change preparation | Add `plan`. A person applies the change with their own tools. |
| Assisted changes | `--allow-writes` with a tenant-admin identity, a client that asks before every write tool, one instance per cluster with `--cluster-name`. |
| Not recommended | Writes with a cluster-admin kubeconfig; writes in an unattended agent; HTTP `--auth=server` on a shared network. |

## Reporting

Found a way around one of the points under "What the server enforces"? Please report it privately: see
[SECURITY.md](../SECURITY.md).
