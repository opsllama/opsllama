# Contributing to opsllama

Thanks for your interest in contributing to **opsllama**!

This project follows the [Contributor Covenant](CODE_OF_CONDUCT.md). By
participating, you agree to uphold it.

## Where to start

- Issues labeled [`good first issue`](https://github.com/opsllama/opsllama/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22) are small, well-scoped tasks ideal for first-time contributors.
- Issues labeled [`help wanted`](https://github.com/opsllama/opsllama/issues?q=is%3Aissue+is%3Aopen+label%3A%22help+wanted%22) are larger pieces ready to pick up.
- Report bugs and suggest features using the [issue templates](https://github.com/opsllama/opsllama/issues/new/choose). For larger architectural changes, please open an issue first to align on the approach before writing code.

## Development setup

You need **Go 1.26.11 or later**, `git`, and optionally `helm` (`v3.16.3`) and
`kubeconform` if modifying the Helm chart under `charts/opsllama/`.

Enable the repository's git hooks so commits and pushes match CI checks:

```bash
git config core.hooksPath .githooks
```

## Architectural invariants

Every PR must preserve opsllama's core safety boundaries:

- **No shell execution in tools or agent:** `os/exec`, `syscall.Exec`, and
  `syscall.ForkExec` are strictly banned in `internal/tools/` and
  `internal/agent/` (enforced by `forbidigo` in `.golangci.yml` and CI). All
  integrations must use Go SDKs or typed HTTP clients.
- **Closed JSON schemas & bounded output:** Every tool parameter schema must be
  strictly typed and bounded; all tool responses must flow through secret
  scrubbing (`internal/sanitize`) and byte budgets (`internal/guard`).
- **Opt-in write tools:** Mutating operations must remain disabled by default
  behind explicit capability flags (`--enable-*`), scoped to `--namespace` /
  `--write-namespaces`, and recorded to the audit log (`internal/audit`).
- **Action pinning:** All GitHub Actions in `.github/workflows/` must come from
  allowed owners and be pinned to full 40-character commit SHAs (verified by
  `internal/build/actions_policy_test.go`).

## Coding style

Go code follows [Effective Go](https://go.dev/doc/effective_go) and the
[Go Code Review Comments](https://go.dev/wiki/CodeReviewComments). It must be
formatted with `gofmt -s` and pass `go vet` and `golangci-lint` with the
repository's [`.golangci.yml`](.golangci.yml) (govet, staticcheck, errcheck,
revive, gosec, gocritic and forbidigo, among others). CI fails on any
formatting difference or lint finding. GitHub Actions workflows must use
SHA-pinned actions from allowed owners, and the Helm chart must pass
`helm lint` and `kubeconform`.

## Commit messages

This repository uses [Conventional Commits](https://www.conventionalcommits.org/)
and automated releases via `release-please`.

- Format: `<type>(<scope>): <description>` (allowed types: `feat`, `fix`, `docs`,
  `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`). Pull
  requests are squash-merged, so the pull request title must follow it too.
- Sign off every commit (see [Developer Certificate of Origin](#developer-certificate-of-origin)).
- Commit signing (SSH or GPG) is strongly encouraged. Commits that reach `main`
  must be signed; squash merges are signed by GitHub.
- Do not include AI tool attribution trailers in commit messages (checked by
  `.githooks/commit-msg` and CI).

## What a pull request needs

Run the full quality gate locally before opening a pull request:

```bash
./scripts/check.sh
```

This checks `gofmt -s`, `go vet ./...`, unit tests (with `-race` on `agent`,
`guard`, and `audit`), `go mod tidy` / `go mod verify`, the `os/exec` ban,
`golangci-lint`, and `govulncheck`.

If you modify `charts/opsllama/`, also validate the chart:

```bash
helm lint charts/opsllama
helm template opsllama charts/opsllama | kubeconform -strict -summary -kubernetes-version 1.30.0
```

A pull request is accepted when:

- **New functionality comes with tests.** A new tool, flag or behavior needs
  automated tests in the same pull request that exercise it, using the fakes in
  `internal/testfakes` or a fake client rather than a live system.
- **Bug fixes come with a regression test** that fails without the fix, unless
  that is impractical, in which case the pull request explains why.
- **All tests pass and coverage does not drop.** Codecov patch coverage and the
  SonarQube quality gate run on every pull request, and the project keeps
  statement coverage above 80%.
- **Static analysis is clean:** `golangci-lint`, CodeQL and SonarQube report no
  new issues. Fix the cause rather than suppressing a finding; if a suppression
  is unavoidable, explain it in a comment next to it.
- **The architectural invariants above still hold**, and documentation in
  `README.md` and `docs/` is updated for any user-visible change.
- **Every commit is signed off** and the title follows Conventional Commits.
- **A code owner approves it**, as described in [GOVERNANCE.md](GOVERNANCE.md).

## Developer Certificate of Origin

Every commit in a pull request must carry a `Signed-off-by:` line. By adding it
you certify that you wrote the change, or otherwise have the right to submit it
under the project's license, as set out in the
[Developer Certificate of Origin](https://developercertificate.org/). The line
must use the same email address as the commit author. `git commit -s` adds it
for you:

```text
Signed-off-by: Your Name <you@example.com>
```

To sign off commits already on your branch, run
`git rebase --signoff origin/main`. The `Commit hygiene` CI job checks every
commit in the pull request. Commits authored by Dependabot, GitHub Actions or
the project's release app are exempt in the pull requests those bots open.

## Governance and architecture

[GOVERNANCE.md](GOVERNANCE.md) explains how decisions are made and who holds
which role, and [docs/ROADMAP.md](docs/ROADMAP.md) what is planned.
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) describes how the code is laid
out, including how to add a tool, and
[docs/SECURITY_MODEL.md](docs/SECURITY_MODEL.md) the security properties a
change must preserve.

## Reporting security issues

Do **not** open a public GitHub issue for security vulnerabilities. Follow the
process in [SECURITY.md](SECURITY.md).
