# Changelog

Notable changes to cozystack-mcp. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions
follow [Semantic Versioning](https://semver.org/). Before 1.0 a minor version may change tool inputs or outputs.

## Unreleased

## [0.6.1] - 2026-12-18

The first public release. Versions up to 0.6.0 were developed in a private repository; their entries are kept below
for the record, but their tags and commits are not part of this repository.

### Added
- Documentation for people outside the project: a new README, `docs/guard-rules.md` (every rule with its reason),
  `docs/architecture.md`, `docs/threat-model.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, `NOTICE`.
- CI: race tests, golangci-lint, govulncheck, gitleaks over the whole history, a GoReleaser snapshot build.
- Release workflow: GoReleaser builds binaries for Linux, macOS and Windows (amd64, arm64) with checksums and SBOMs;
  the checksums are signed with cosign (keyless).
- Contributions need a DCO sign-off; a `dco` check runs on pull requests.

### Security
- Go 1.27.5 and `golang.org/x/net` v0.65.0: fixes for vulnerabilities that govulncheck reported as reachable in 0.6.0
  (standard library, HTTP/2 and IDNA code).

### Changed
- The HTTP listener limits the time a client may take to send request headers (10 s).

## 0.6.0 - 2026-12-17

Cozystack v1.8.

### Added
- `cluster_info` tool and `--check` flag: which cluster, which identity, what works, and the fix for what does not.
- `--cluster-name` (shown in instructions, plans and errors; confirmation tokens are bound to it), `--as` and
  `--as-group` impersonation, `COZYSTACK_MCP_*` environment defaults, `--silence-hint`.
- Checks from the cluster's own schemas: a change to an immutable field blocks; a field the schema does not know warns
  (for example `Kubernetes.nodeGroups` after worker pools moved to `KubernetesNodes`).
- Guard rules: `KubernetesNodes` pools (naming, changes that replace every worker, `talos.sysctls`, pause), OpenBAO seal,
  version downgrades, Postgres `createRole`, Kafka external users, Bucket `publicRead`, memory without a unit, VM boot
  disk and cloud-init, VMDisk source, hostnames under the tenant apex, Harbor public ingress, and a note about storage
  alerts when replicated volumes are created or deleted.
- Tests run against the 29 ApplicationDefinitions of Cozystack v1.8.0.

### Changed
- Errors say which cluster and identity failed and how to fix it (`CREDENTIALS FAILED`, `NOT AUTHENTICATED`,
  `FORBIDDEN`, `TLS FAILED`, `NOT A COZYSTACK API`, `CLUSTER UNREACHABLE`). Requests time out after 30 s.
- Tenant quotas: only quotas on cpu, memory or ephemeral-storage block; others warn (v1.8 behaviour).

### Fixed
- `plan_create_app` no longer issues a token when the existence check itself failed.

## 0.5.0 - 2026-11-21

### Added
- `inspect_app`: an app's pods, containers, native sidecars, restarts, last termination reason, requests and limits, and
  optional log tails with credential-looking values masked.
- `--toolsets` (`apps`, `inspect`, `backups`, `plan`, `write`) to give each agent only the tools its job needs.

## 0.4.0 - 2026-11-21

### Added
- Seven guard rules from v1.6 operations and the v1.7 release notes: Harbor without a storage class, Postgres system
  databases, OpenBAO with several replicas, database passwords in the spec, the Postgres restart window, version change
  as a migration, external exposure.

## 0.3.3 - 2026-10-25

### Fixed
- Schema defaults are applied recursively, as the API server does. `plan_create_app` rejected a minimal Postgres spec.

## 0.3.2 - 2026-10-23

### Fixed
- `describe_app_kind` returns the schema as an object; every kind with a real schema failed output validation.

## 0.3.1 - 2026-10-22

### Fixed
- The reported version (v0.3.0 still said 0.2.0).

## 0.3.0 - 2026-10-22

### Added
- Guard rules for platform traps: Bucket users created together with the bucket, the MariaDB primary Service, the
  default ClickHouse version, the real client IP behind a tenant ingress.

## 0.2.0 - 2026-10-21

### Added
- `operational` in `list_apps` and `get_app`, from Cozystack's WorkloadMonitors (`Ready` only means the Helm release
  installed).
- Plans validate the resulting spec against the kind's OpenAPI schema, after defaults.
- Streamable HTTP with `--auth=passthrough`: each request's Bearer token is the identity, the server's own credentials
  are dropped, and confirmation tokens are bound to the caller.

## 0.1.0 - 2026-10-21

Not tagged.

### Added
- Read tools generic over ApplicationDefinitions; client-side plans (no server-side dry-run); the first guard rules;
  writes only with `--allow-writes` and an HMAC confirmation token bound to the exact change.

[0.6.1]: https://github.com/qazystack/cozystack-mcp/releases/tag/v0.6.1
