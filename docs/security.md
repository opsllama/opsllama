# Security model

Why the model cannot run commands, where your data goes, what gets redacted, and how releases are signed.

## No shell, only typed tools

Every tool is a typed Go client with a JSON schema for its arguments. Process execution (`os/exec`, `syscall`) is banned in tool and agent code by static analysis in CI, so there is no path from model output to a shell, and kubeconfig `exec` plugins are never executed (only exact `gke-gcloud-auth-plugin`, `aws eks get-token --cluster-name <name>`, and `aws-iam-authenticator token -i <name>` entries are handled in-process via Google ADC or presigned AWS STS tokens; all other `exec` blocks and unknown flags are rejected). Skills are read as Markdown only and cannot run scripts.

## Where data goes

opsllama supports self-hosted Ollama, vLLM and llama.cpp servers. The vLLM and llama.cpp backends use a Go standard-library OpenAI-compatible client without adding an external LLM SDK. Before connecting, that client rejects configured URLs matching a built-in list of known commercial LLM API hostnames (OpenAI, Azure OpenAI, Anthropic, Gemini, Mistral, Cohere, OpenRouter, Together, Groq, Fireworks, DeepSeek, and AWS Bedrock Runtime; see `internal/llm/openaicompat/host_policy.go`). Ollama continues to use its existing client. The list is checked by hostname only, so it does not prove an endpoint is yours or private. CI fails if a commercial LLM SDK is added to the dependencies. By default Ollama is `http://localhost:11434`, vLLM is `http://localhost:8000`, and llama.cpp is `http://localhost:8080`. If you point `--ollama-host`, `OLLAMA_HOST`, or `--llm-host` elsewhere, cluster metadata and redacted logs travel over the network to that host, and opsllama warns at startup. Use only hosts you control, over TLS or a private network.

The CLI sends no analytics. Telemetry goes only to an OTLP endpoint you configure.

## Secret redaction

Tool output is scrubbed before it reaches the model or the logs: JWTs, AWS keys, GitHub, GitLab and Slack tokens, and password fields in pod logs, labels, kubeconfig errors and MCP responses.

## Least privilege by default

Write tools are not registered unless enabled, and they fail closed without a write scope. AWS services, GitOps and autoscaling tools are each behind their own flag. MCP tools that are not marked read-only are filtered out.

## Release integrity

Container images are distroless, run as non-root (uid 65532) and are signed with Cosign. Each release has SPDX SBOMs and SLSA build provenance you can verify, and the Helm chart is published as a signed OCI artifact.

```bash
cosign verify ghcr.io/opsllama/opsllama:vX.Y.Z \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

[Releasing](RELEASING.md#verifying-a-release) has the full set of verification commands for images, archives and the chart.
