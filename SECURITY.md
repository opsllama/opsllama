# Security notes

## Go toolchain

The `go` directive in `go.mod` is kept at a patch release that carries the
current standard-library security fixes, and CI builds with it via
`go-version-file: go.mod`. Standard-library advisories are therefore closed by
bumping that directive rather than being tracked below. At the time of writing
that is `go 1.26.6`, which closed GO-2026-5026, GO-2026-5942, GO-2026-5972,
GO-2026-6088, GO-2026-6089, GO-2026-6090, GO-2026-6091 and GO-2026-6218.

## Known govulncheck findings

### GO-2025-4251, GO-2025-3824, GO-2025-3695, GO-2025-3689, GO-2025-3582, GO-2025-3559, GO-2025-3558, GO-2025-3557, GO-2025-3548

**Module:** `github.com/ollama/ollama`  
**Affects:** Ollama *server* — missing authentication on management endpoints.  
**Impact on opsllama:** None. opsllama is an **API client** that calls an existing Ollama server.
It imports `github.com/ollama/ollama/api` for client types only; it does not host or expose any Ollama server endpoints.  
**Status:** No patched release exists for these advisories — the Go vulnerability
database records no fixed version for them, so upgrading the pinned client (see `go.mod`)
does not clear them. The one exception, `GO-2025-3548`, was fixed in `v0.4.0` and is
already behind the pinned version.
Track upstream: https://github.com/ollama/ollama/security/advisories  
**Mitigations:** Run the Ollama server only on trusted networks or localhost (the default).
Do not expose the Ollama server port publicly.
