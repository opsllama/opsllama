# Models and hardware

Which Ollama models work, how much memory they need at a given context size, and what to expect from smaller models.

## Any tool-calling model

opsllama works with any Ollama model that supports tool calling; pass its tag to `--model`. The tested models below are examples, not a requirement. Larger models chain evidence across logs, metrics and events more reliably; smaller ones are faster and fit on more hardware.

## Model flags

| Flag | Environment variable | Default |
| --- | --- | --- |
| `--model` | `OPSLLAMA_MODEL` | `qwen3.8:27b` |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | `http://localhost:11434` |
| `--num-ctx` | `OPSLLAMA_NUM_CTX` | `131072` (`0` uses the Ollama server default) |
| `--num-predict` | `OPSLLAMA_NUM_PREDICT` | `8192` tokens per turn (`0` uses the server default) |
| `--enable-thinking` | `OPSLLAMA_ENABLE_THINKING` | `false`: thinking is off on tool turns and on for the final report |

opsllama talks only to Ollama. Hosted LLM APIs are not supported. If `--ollama-host` points at another machine, cluster metadata and redacted logs travel to it over the network; see [Security model](security.md#where-data-goes).

## Memory sizing

The context window costs memory on top of the model weights. Keep both in GPU memory (or unified memory on Apple Silicon); once Ollama spills to system RAM, each turn slows down sharply.

- 12B to 27B models at 4-bit: plan for 16 GB to 24 GB, or 24 GB to 32 GB and up with a full 131072-token context.
- Smaller cards: lower `--num-ctx` to 65536 or 32768, or use `--num-ctx 0` for the Ollama server default.
- Apple Silicon: MLX builds of a model often run faster than the GGUF equivalent in unified memory.

## Accuracy

Local models can misread an error, miss an upstream cause or connect unrelated warnings. Models around 12B parameters and below are noticeably weaker at multi-step reasoning. The final report keeps direct tool observations (`evidence`, checked against the tools that actually ran) apart from unconfirmed `hypotheses`, each with a `confirm_by` check. Read the cited evidence and confirm open hypotheses before acting, especially before enabling a recovery action.

Turn and tool-call limits (`--max-iterations`, `--max-tool-calls`) default to `0`, unlimited, so a local model can finish a thorough check. Runs are still bounded by `--max-repeated-calls` (3), `--max-duration` (15m), byte caps and context summarization.

## Tested models

Five Kubernetes scenarios (CrashLoop/OOM, Pending scheduling, 503 endpoints, node memory pressure evictions, GPU exhaustion) at `--num-ctx 131072`. Results vary with hardware.

| Model | Skills loaded | Completed reports | 5-case runtime | Notes |
| --- | --- | --- | --- | --- |
| `qwen4:35b-a3b-q4_K_M` | 5 / 5 | 5 / 5 | 90.15s | Fast MoE execution; requires Ollama >= 0.40.21 |
| `qwen3.8:27b` | 5 / 5 | 5 / 5 | 233.12s | Default `--model`; thorough evidence gathering |
| `gemma4:26b` | 5 / 5 | 5 / 5 with unlimited turns; 4 / 5 with `--max-iterations 20` (stopped at the cap on `service-5xx-endpoints`) | 45.53s | Fastest responses; leave turns uncapped |
| `gemma4:12b-it-q8_0` | 5 / 5 | 5 / 5 | 303.58s | Smaller 12B footprint; slower per turn and less capable on complex reasoning |
