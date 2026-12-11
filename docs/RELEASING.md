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
