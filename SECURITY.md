# Security notes

## Known govulncheck findings

### GO-2025-4251, GO-2025-3824, GO-2025-3695, GO-2025-3689, GO-2025-3582, GO-2025-3559, GO-2025-3558, GO-2025-3557, GO-2025-3548

**Module:** `github.com/ollama/ollama`  
**Affects:** Ollama *server* — missing authentication on management endpoints.  
**Impact on sre-agent:** None. sre-agent is an **API client** that calls an existing Ollama server.
It imports `github.com/ollama/ollama/api` for client types only; it does not host or expose any Ollama server endpoints.  
**Status:** `v0.22.1` is the latest available release. No patched client version exists yet.
Track upstream: https://github.com/ollama/ollama/security/advisories  
**Mitigations:** Run the Ollama server only on trusted networks or localhost (the default).
Do not expose the Ollama server port publicly.
