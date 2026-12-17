# Contributing

Thank you for looking. Issues and pull requests are welcome, especially guard rules that come from a real incident.

This is an unofficial community project. Bugs in Cozystack itself belong in
[cozystack/cozystack](https://github.com/cozystack/cozystack/issues).

## Build and test

You need Go (the version in `go.mod`) and, for the full local check, `golangci-lint` v2 and `gitleaks`.

```sh
make build      # bin/cozystack-mcp
make test       # go test -race ./...
make lint       # golangci-lint
make vuln       # govulncheck
make secrets    # gitleaks over the whole history
make check      # all of the above, what CI runs
```

Tests need no cluster. If you verified a change on a live Cozystack, say which version in the pull request.

## Ground rules

These are the properties the project exists for. A change that weakens one needs a very good reason and its own
discussion first.

1. **Plans never write.** No request that carries a manifest goes to the cluster from a `plan_*` tool, and no
   server-side dry-run anywhere.
2. **Writes only with `--allow-writes` and a confirmation token** bound to the exact change.
3. **No override for `block`** in the tool surface.
4. **The caller's identity only.** The server gains no privileges of its own.
5. **Tools never return credentials.**
6. **Generic over kinds.** Tools do not name application kinds; only guard rules do.

## Proposing or changing a guard rule

Open an issue with the "Guard rule" template, or a pull request. A rule needs:

- **What goes wrong**, concretely: what the user changes and what the platform then does.
- **The Cozystack version** it was seen on, and a link to a release note, issue or chart line when one exists.
- **A severity** with a reason. `block` is for changes that cannot work or that destroy data without a way back;
  `warn` is for changes that are legitimate when made on purpose.
- **A message** that says what happens and what to do instead. The person who reads it has not read this repository.
- **A test** in `internal/guard`, and a row in [docs/guard-rules.md](docs/guard-rules.md).

Rules must be pure functions of the `Change`: no I/O. If a rule needs a fact from the cluster, add it to `Change` in
`internal/tools`.

When Cozystack fixes a trap upstream, keep the rule while unfixed versions are in the
[compatibility table](README.md#compatibility) and name the fixed version in the message.

## Examples and test data

Use placeholders: `tenant-example`, `example.org`, `10.0.0.0/8` addresses. Do not paste names, hostnames, addresses or
log lines from a real installation, in code, tests, issues or pull requests.

## Commits and pull requests

- Keep a pull request to one topic. Add a line to `CHANGELOG.md` under "Unreleased" for anything a user would notice.
- **Sign off every commit** (`git commit -s`). The `Signed-off-by: Your Name <you@example.org>` line certifies the
  [Developer Certificate of Origin](https://developercertificate.org/): you have the right to submit the work under the
  project's licence. The name and address must match the commit author. A pull request with an unsigned commit fails
  the `dco` check; fix it with `git rebase --signoff main` and a force push to your branch.
- CI must be green: the DCO check, tests, vet, lint, govulncheck, the licence check, the secret scan and a release
  build.
- By contributing you agree that your contribution is licensed under Apache-2.0.

## Releases

Maintainers tag `vX.Y.Z` on `main`. The release workflow builds the binaries, checksums and SBOMs with GoReleaser and
attaches them to the GitHub release.

## Code of conduct

This project follows the [Contributor Covenant](CODE_OF_CONDUCT.md).
