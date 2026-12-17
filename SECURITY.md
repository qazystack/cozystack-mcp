# Security policy

## Supported versions

Only the latest release gets security fixes. The project is pre-1.0: please upgrade rather than wait for a backport.

## Reporting a vulnerability

Please do **not** open a public issue, discussion or pull request for a vulnerability.

Report it privately through one of these channels:

1. **GitHub private vulnerability reporting** (preferred): the repository's **Security** tab → **Report a
   vulnerability** (<https://github.com/qazystack/cozystack-mcp/security/advisories/new>).
2. E-mail: <security@hbs.kz>.

Please include the version (`cozystack-mcp --version`), how the server was started (flags, stdio or HTTP), the Cozystack
version if it matters, and the steps to reproduce. Do not include real credentials, tokens or customer data.

We aim to acknowledge a report within 5 working days and to agree a disclosure date with you. Fixes are released as a
new version with a note in the [changelog](CHANGELOG.md) and a GitHub security advisory.

## What counts

The guarantees the server makes are listed in the [threat model](docs/threat-model.md) under "What the server
enforces". A way around any of them is a vulnerability, for example:

- a write without `--allow-writes`, or without a valid confirmation token;
- a confirmation token accepted for a different change, object, cluster or caller;
- a `block` finding that can be bypassed through the tools;
- the server acting with its own credentials for an HTTP passthrough caller;
- a credential returned by a tool or written to the server's log.

The points under "What it does not enforce" are known limits, not vulnerabilities, but ideas for narrowing them are
welcome as ordinary issues.

A guard rule that is missing or out of date for a Cozystack version is a bug, not a vulnerability: please open an
issue. A vulnerability in Cozystack itself belongs to the
[Cozystack security policy](https://github.com/cozystack/cozystack/blob/main/SECURITY.md).
