# Security Policy

## Supported Versions

| Version | Supported          |
| ------- | ------------------ |
| Latest release | :white_check_mark: |
| Older releases | :x:                |

Fixes, including security fixes, ship in the next release and are not
backported to older lines.

## Reporting a Vulnerability

We take the security of this project seriously. If you believe you have found a
security vulnerability, please report it responsibly.

**Please do NOT report security vulnerabilities through public GitHub issues.**

Instead, please use
[GitHub's private vulnerability reporting](https://github.com/opsllama/opsllama/security/advisories/new)
to submit your report.

You should receive a response within 48 hours. If for some reason you do not,
please follow up to ensure we received your original report.

Please include the following information in your report:

- Type of issue (e.g., credential leakage, privilege bypass, path traversal, etc.)
- Full paths of source file(s) related to the issue
- The location of the affected source code (tag/branch/commit or direct URL)
- Any special configuration required to reproduce the issue
- Step-by-step instructions to reproduce the issue
- Proof-of-concept or exploit code (if possible)
- Impact of the issue, including how an attacker might exploit it

## How reports are handled

1. We acknowledge the report within 48 hours and keep the discussion in the
   private advisory.
2. We reproduce the issue, assess its severity with CVSS, and tell you whether
   we accept it as a vulnerability. If we do not, we explain why.
3. We develop the fix in the advisory's temporary private fork, with tests, so
   it stays private until release. You are welcome to review it there.
4. We release the fix in a new patch version, signed and published by the
   release workflow, and list it in [CHANGELOG.md](CHANGELOG.md). We aim to ship
   a fix within 60 days of the report, and sooner for critical issues.
5. We publish the GitHub security advisory and request a CVE for it.
6. We credit you in the advisory and in the CHANGELOG entry, by the name or
   handle you choose, unless you ask to stay anonymous.

## Preferred Languages

We prefer all communications to be in English.

## Disclosure Policy

We follow the principle of
[Coordinated Vulnerability Disclosure](https://en.wikipedia.org/wiki/Coordinated_vulnerability_disclosure).

---

## Security Notes

### Go toolchain

The `go` directive in `go.mod` is kept at a patch release that carries the
current standard-library security fixes, and CI builds with it via
`go-version-file: go.mod`. At the time of writing that is `go 1.26.12`.

### Audit log file permissions

- **Unix:** Opening `--audit-file` uses `O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC` with
  creation mode `0600` and verifies on the open file descriptor (`fstat`) that
  the target is a regular file with no group/other permission bits (`0600` or
  stricter).
- **Windows:** Opening `--audit-file` uses `FILE_FLAG_OPEN_REPARSE_POINT` to
  reject symlinks/reparse points, but inherits the parent directory's ACLs. Run
  opsllama with `--audit-file` inside a user-restricted directory on Windows.

### Local Ollama and remote host caution

- **Local Ollama only:** `opsllama` only talks to the Ollama API. Third-party cloud LLM SDKs and external APIs (OpenAI, Anthropic, Gemini) are not compiled in or supported.
- **Non-localhost `--ollama-host`:** By default `opsllama` connects to `http://localhost:11434`. If you set `--ollama-host` or `OLLAMA_HOST` to a remote host, `opsllama` logs a startup warning because Kubernetes state and scrubbed tool outputs cross the network to that server. Run remote Ollama instances only over trusted private networks (VPN/VPC/TLS) with port access restricted.

### Known govulncheck findings

#### GO-2025-4251, GO-2025-3824, GO-2025-3695, GO-2025-3689, GO-2025-3582, GO-2025-3559, GO-2025-3558, GO-2025-3557

**Module:** `github.com/ollama/ollama`  
**Affects:** Ollama *server* — missing authentication / resource limits on server management endpoints.  
**Impact on opsllama:** None. opsllama is an **API client** that calls an existing Ollama server.
It imports `github.com/ollama/ollama/api` for client types only; it does not host or expose any Ollama server endpoints.  
**Status:** No patched release exists for these advisories — the Go vulnerability
database records `Fixed: N/A` for them, so upgrading the pinned client (`go.mod`)
does not clear them.  
Track upstream: https://github.com/ollama/ollama/security/advisories  
**Mitigations:** Run the Ollama server only on trusted networks or localhost (the default).
Do not expose the Ollama server port publicly.
