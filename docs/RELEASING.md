# Releasing

Releases are cut by [release-please](https://github.com/googleapis/release-please)
from Conventional Commits on `main`. The mechanics (version computation, the
manual override workflow, labels and the release GitHub App) are in the
README's [Releases](../README.md#releases) section. This page is the release
manager's checklist and describes how releases are signed and verified.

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

## What is signed

| Artifact | Signature | Provenance |
|----------|-----------|------------|
| Archives and packages | `checksums.txt.sigstore.json`, a keyless cosign signature over `checksums.txt` | `opsllama_X.Y.Z.intoto.jsonl` (SLSA v1), also recorded as a GitHub attestation |
| Container image | keyless cosign signature in the registry | SLSA build provenance attestation; SPDX SBOM attestations |
| Helm chart | keyless cosign signature in the registry | — |

Signing is keyless: cosign obtains a short-lived certificate for the GitHub
Actions workflow identity through OIDC, and the signature is recorded in the
Sigstore transparency log. There is no long-lived signing key to protect or
hand over.

Version tags are created by the release GitHub App through the GitHub API and
are not themselves cryptographically signed. Verify a release through its
artifacts' signatures and provenance instead.

## Verifying a release

Use Cosign 3 or newer.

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
gh attestation verify oci://ghcr.io/opsllama/opsllama:vX.Y.Z --repo opsllama/opsllama

# Helm chart
cosign verify ghcr.io/opsllama/charts/opsllama:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/chart-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Reproducible builds

Release binaries are built with `-trimpath`, without cgo, and with the build
date and file timestamps taken from the commit, so building the same tag with
the same Go version produces the same binaries.
