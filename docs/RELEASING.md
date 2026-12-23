# Releasing

Releases are cut by [release-please](https://github.com/googleapis/release-please)
from [Conventional Commits](https://www.conventionalcommits.org/) on `main`.
This page has the release manager's checklist, how versions are computed, and
how releases are signed and verified.

## Cutting a release

1. Check that `main` is green and that nothing planned for the release is still
   open in its [milestone](https://github.com/opsllama/opsllama/milestones).
2. Review the open release pull request (`chore: release X.Y.Z`). It updates
   `CHANGELOG.md`, `internal/build.Version` and the Helm chart `version` and
   `appVersion`. Its CI must pass like any other pull request.
3. Merge it. release-please, running as the `opsllama-release` GitHub App,
   creates the `vX.Y.Z` tag and the GitHub release **as a draft**. Releases in
   this repository are immutable: once published, assets cannot be added or
   replaced and the tag is locked, so everything is attached while the release
   is still a draft.
4. Watch the tag-driven workflows finish:
   - **Release (binaries)** (`goreleaser.yaml`): archives, `.deb` and `.rpm`
     packages, `checksums.txt` and its signature, SLSA provenance, and the
     Homebrew cask in `opsllama/homebrew-tap`.
   - **Release** (`release.yml`): the multi-arch container image, its cosign
     signature, SBOM attestations and build provenance, and the SBOMs attached
     to the release.
   - **Chart release** (`chart-release.yaml`): the signed OCI Helm chart.
5. **Publish release** (`release-publish.yaml`) publishes the draft once both
   Release workflows have succeeded for the tag. If one fails, the draft stays
   unpublished: fix the cause on `main` and re-run the failed workflow for the
   same tag, and the release is published when it passes. Never publish the
   draft by hand before its assets are attached, and do not move or recreate a
   published tag; a broken published release is superseded by a new patch
   version.
6. Verify the published release as described below.

## Version pull requests

release-please runs on every push to `main`
(`.github/workflows/release-please.yaml`) and maintains a single release pull request:

- The next semantic version is computed from commits since the last tag
  (`fix:` → patch, `feat:` → minor, `feat!:`/`BREAKING CHANGE:` → major).
- `CHANGELOG.md`, `internal/build.Version`, and the Helm chart `version`/`appVersion`
  are updated in the PR.
- The PR is labelled `release` and assigned to the maintainer.
- Merging it creates the `vX.Y.Z` tag, which drives the binary and image publish jobs.

```text
feat: add karpenter drift detection   →  release PR titled "chore: release 0.4.0"
fix: handle empty event list          →  release PR titled "chore: release 0.3.1"
```

## Manual override

For an emergency major bump, a hotfix, or a pre-release line, the
**release-override** workflow (`.github/workflows/release-override.yaml`)
delegates the requested version to `release-please` on demand, without waiting
for the next conventional commit on `main`:

```bash
gh workflow run release-override.yaml -f bump=major
gh workflow run release-override.yaml -f bump=patch -f prerelease=true
```

| Input | Values | Default | Effect |
| --- | --- | --- | --- |
| `bump` | `patch` \| `minor` \| `major` | `patch` | Semver component to bump from the baseline in `.release-please-manifest.json` |
| `prerelease` | `true` \| `false` | `false` | Produce `vX.Y.Z-rc.N` instead of a stable release, picking the next free `rc` number |

It computes the next version from the baseline recorded in
`.release-please-manifest.json` (the source of truth maintained by
`release-please`). Tags are consulted only to pick the next free `rc` number. A
baseline that is already a release candidate continues its line
(`prerelease: true`) or is finalised to its stable core (`prerelease: false`);
in that state `bump` does not apply, and the run says so. A computed version
that is not strictly greater than the baseline aborts the workflow rather than
renumbering the tree downwards.

Instead of rewriting version files or imitating a `release-please` PR directly,
the workflow delegates the release through a two-PR `Release-As` handoff:

1. `release-override.yaml` creates a server-side signed empty commit via the
   GitHub Git Data API (`POST /repos/{repo}/git/commits` without explicit
   `author`/`committer`) carrying a `Release-As: X.Y.Z` footer on branch
   `release-override/X.Y.Z`, and opens a PR labelled `release` (deliberately
   omitting `autorelease: pending`).
2. Merging that PR lands the `Release-As: X.Y.Z` commit on `main`. If using
   squash merge, keep the `Release-As: X.Y.Z` footer in the commit message.
3. `release-please.yaml` runs on the push to `main` and opens or updates the
   standard `release-please--branches--main` release PR (`chore: release X.Y.Z`),
   updating `CHANGELOG.md`, `internal/build.Version`, the Helm chart
   `version`/`appVersion`, and `.release-please-manifest.json` with both
   `release` and `autorelease: pending`.
4. Merging the `release-please` PR cuts the `vX.Y.Z` tag and draft GitHub
   release, triggers all publishers (`goreleaser.yaml`, `release.yml`, and
   `chart-release.yaml`), and lets `goreleaser.yaml` post its release summary
   comment on the `release-please--branches--main` PR.

`internal/build/release_labels_test.go` enforces this `Release-As` delegation
contract (including keeping `autorelease: pending` exclusively on
`release-please`'s own PR).

## Release GitHub App

Release workflows authenticate as a GitHub App owned by the `opsllama`
organization instead of a personal access token. Each job mints a token that
expires within an hour and is limited to what it needs:

| Workflow | Token scope |
|----------|-------------|
| `release-please.yaml`, `release-override.yaml` | `opsllama/opsllama`: contents and pull requests (write) |
| `goreleaser.yaml` | `opsllama/homebrew-tap`: contents (write), to publish the cask |

The app needs **Contents** and **Pull requests** (read and write) repository
permissions and must be installed on `opsllama` and `homebrew-tap`. Configure
it in this repository with:

- the `RELEASE_APP_CLIENT_ID` Actions **variable** (the app's client ID), and
- the `RELEASE_APP_PRIVATE_KEY` Actions **secret** (a private key generated for the app).

Without the app, release-please falls back to `GITHUB_TOKEN` with a warning.
That fallback is degraded on purpose: GitHub does not start new workflow runs
for events created with `GITHUB_TOKEN`, so a tag cut with it never triggers
`goreleaser.yaml` or `release.yml` (no binaries, no container image), and
release pull requests opened with it do not run CI.

## What a tag publishes

| Workflow | Produces |
| --- | --- |
| `.github/workflows/goreleaser.yaml` | Cross-platform binaries, `.deb`/`.rpm`, Homebrew tap |
| `.github/workflows/release.yml` | Multi-arch container image, SBOM, cosign signatures, build provenance |

## Helm chart publishing

When `charts/opsllama/Chart.yaml`'s `version` changes on `main`, the **chart-release**
workflow (`.github/workflows/chart-release.yaml`) packages the chart, pushes it to
`oci://ghcr.io/opsllama/charts`, and signs it with [cosign](https://docs.sigstore.dev/):

```bash
helm pull oci://ghcr.io/opsllama/charts/opsllama --version X.Y.Z

cosign verify \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/chart-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/opsllama/charts/opsllama:X.Y.Z
```

A version is skipped only when it is already published **and** carries a valid
signature. If signing fails after the push succeeded, the next run republishes
and re-signs that version rather than treating it as done. `force` is a boolean
`workflow_dispatch` input defaulting to `false`; dispatching with `force: true`
re-signs even a version that already verifies.

## What is signed

| Artifact | Signature | Provenance |
|----------|-----------|------------|
| Archives and packages | `checksums.txt.sigstore.json`, a keyless cosign signature over `checksums.txt` | `opsllama_X.Y.Z.intoto.jsonl` (SLSA v1), also recorded as a GitHub attestation |
| macOS binaries | Apple Developer ID code signature, notarized by Apple, when the macOS signing secrets are configured | Covered by the archive provenance above |
| Container image | keyless cosign signature in the registry | SLSA build provenance attestation; SPDX SBOM attestations |
| Helm chart | keyless cosign signature in the registry | — |

Signing is keyless: cosign obtains a short-lived certificate for the GitHub
Actions workflow identity through OIDC, and the signature is recorded in the
Sigstore transparency log. There is no long-lived signing key to protect or
hand over.

Version tags are created by the release GitHub App through the GitHub API and
are not themselves cryptographically signed. Verify a release through its
artifacts' signatures and provenance instead.

### Container image details

Every released image (the `:vX.Y.Z`, `:vX.Y`, `:latest` and `:edge` tags) is
signed and carries one SPDX SBOM attestation per platform, for `linux/amd64`
and `linux/arm64`. A single document generated from the multi-arch index would
describe only the runner's own architecture. Signing and attestation both
complete against the build digest before any public tag is promoted, so a
release tag never points at an unsigned image.

Both `linux/amd64` and `linux/arm64` are built to a local OCI layout and scanned
by Trivy **before** logging in to or pushing anything to GHCR; a failing scan
aborts the run without publishing any manifest or `:sha-<commit>` tag. Once the
vulnerability gate passes, the exact scanned multi-arch index is pushed to an
intermediate `:sha-<commit>` staging tag for keyless cosign signing and
per-platform SBOM attestation, and only after signing and attestation succeed
are the public release tags (`:vX.Y.Z`, `:vX.Y`, `:latest`, `:edge`) promoted.
Treat only those promoted tags as released artifacts; `cosign verify` fails on
an unpromoted staging tag by design.

SLSA v1.0 build provenance is attached to version tags only; `:edge` omits it.
The provenance is attested from this repository's release workflow, not by an
isolated builder, so it is not SLSA Build L3. It records what built the image
and from which commit.

## macOS signing and notarization

macOS Gatekeeper blocks command-line binaries that are not signed with an
Apple Developer ID and notarized by Apple, and offers to move them to the
Trash. GoReleaser signs and notarizes the `darwin` binaries from the Linux
release runner (`notarize.macos` in `.goreleaser.yaml`). It does so only when
the `MACOS_SIGN_P12` secret is set; without it, releases still publish, with
unsigned macOS binaries.

Setting it up needs an [Apple Developer Program](https://developer.apple.com/programs/)
membership, ideally enrolled as an organization so the certificate names the
project rather than a person.

1. **Developer ID Application certificate.** Create a private key and a
   certificate signing request:

   ```sh
   openssl genrsa -out developer-id.key 2048
   openssl req -new -key developer-id.key -out developer-id.csr -subj "/CN=opsllama"
   ```

   In [Certificates, Identifiers & Profiles](https://developer.apple.com/account/resources/certificates/list),
   create a **Developer ID Application** certificate (G2 Sub-CA) from the CSR
   and download it. Then bundle the key and certificate into a `.p12`:

   ```sh
   openssl x509 -inform DER -in developerID_application.cer -out developer-id.pem
   openssl pkcs12 -export -legacy -inkey developer-id.key -in developer-id.pem -out developer-id.p12
   ```

2. **App Store Connect API key** for notarization. In App Store Connect, go to
   Users and Access → Integrations → App Store Connect API → Team Keys,
   generate a key with the **Developer** role, download the `.p8` file (it can
   be downloaded only once) and note its Key ID and the Issuer ID.

3. **Repository secrets.** Store them without printing them:

   ```sh
   base64 -w0 developer-id.p12 | gh secret set MACOS_SIGN_P12 -R opsllama/opsllama
   gh secret set MACOS_SIGN_PASSWORD -R opsllama/opsllama        # the .p12 export password
   gh secret set MACOS_NOTARY_ISSUER_ID -R opsllama/opsllama
   gh secret set MACOS_NOTARY_KEY_ID -R opsllama/opsllama
   base64 -w0 AuthKey_XXXXXXXXXX.p8 | gh secret set MACOS_NOTARY_KEY -R opsllama/opsllama
   ```

   Then delete the local key, `.p12` and `.p8` files, or keep them only in a
   password manager. The certificate is valid for five years.

To check a released binary on a Mac:

```sh
codesign --verify --strict --verbose=2 opsllama
spctl --assess --type execute --verbose opsllama   # "source=Notarized Developer ID"
```

## Verifying a release

Use Cosign 3 or newer: signatures use the Sigstore bundle format, and image
signatures are stored as OCI 1.1 referrers.

```sh
# Release archives and packages
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/goreleaser\.yaml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
gh attestation verify opsllama_X.Y.Z_linux_amd64.tar.gz --repo opsllama/opsllama

# Container image
cosign verify ghcr.io/opsllama/opsllama:vX.Y.Z \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify-attestation ghcr.io/opsllama/opsllama:vX.Y.Z \
  --type spdxjson \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/opsllama/opsllama:vX.Y.Z --repo opsllama/opsllama

# Helm chart
cosign verify ghcr.io/opsllama/charts/opsllama:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/chart-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Reproducible builds

Release binaries are built with `-trimpath`, without cgo, and with the build
date and file timestamps taken from the commit, so building the same tag with
the same Go version produces the same binaries. The exception is the signed macOS
binaries: the Apple code signature includes a timestamp, so compare their
unsigned build instead.

## Updating the demo sample

Regenerate the captured demo artifacts in [`docs/examples/`](examples/oom-demo.md)
before cutting a minor or major release, or whenever a change modifies:

- the `final_report` JSON schema or human renderer (`internal/agent/report.go`, `internal/agent/render.go`),
- core Kubernetes diagnostic tool output formats shown in the sample (`k8s_list_restarted_pods`, `k8s_get_pod`, `k8s_get_pod_restart_evidence`, `k8s_list_nodes`), or
- the demo scenarios in [`deploy/scenarios/`](../deploy/scenarios/).

Run the capture script against a running local Ollama instance with the default model pulled:

```sh
./scripts/demo.sh
```

Then update the trimmed JSON excerpt in [`README.md`](../README.md) to match `docs/examples/oom-demo-report.json`, and refresh `docs/assets/demo.gif` if the terminal layout or report sections changed.

## Refreshing the model benchmark

Re-run [`scripts/bench-models.sh`](../scripts/bench-models.sh) when cutting a minor or major release, or after changing `internal/prompt/prompt.go`, `internal/agent/`, or core `examples/skills/` runbooks:

```sh
./scripts/bench-models.sh
```

This writes `docs/benchmarks/<YYYY-MM-DD>.md` and `docs/benchmarks/<YYYY-MM-DD>.json`. Update the tested-models tables and benchmark links in [`README.md`](../README.md), [`docs/models-and-hardware.md`](models-and-hardware.md), and [`docs/README.md`](README.md) to point to the latest file.
