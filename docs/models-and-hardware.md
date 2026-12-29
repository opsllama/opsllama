# Models and hardware

Which Ollama models work, how much memory they need at a given context size, and what to expect from smaller models.

## Any tool-calling model

opsllama works with any Ollama model that supports tool calling; pass its tag to `--model`. The tested models below are examples, not a requirement. Larger models chain evidence across logs, metrics and events more reliably; smaller ones are faster and fit on more hardware.

## Minimum requirements

The smallest configuration we recommend is `qwen3.5:4b-q4_K_M` at `--num-ctx 32768`, which fits an 8 GB GPU. In our benchmark it found the cause in 14 of 15 core runs and used about 4 to 5 GB of GPU memory, which leaves room for the desktop. The benchmark host had two RTX 5060 Ti cards; we measured the memory the model took there rather than running it on an 8 GB card. Smaller models fit, but `qwen3.5:2b-q4_K_M` found the cause in only 4 of 15.

- **Minimum:** an 8 GB GPU with `ollama pull qwen3.5:4b-q4_K_M` and `opsllama --model qwen3.5:4b-q4_K_M --num-ctx 32768`.
- **Recommended:** 24 GB or more for `qwen3.8:27b` (the default) or `gemma4:26b` at the full 131072-token context. Both found the cause in all 15 core runs.
- We haven't benchmarked CPU-only machines or Apple Silicon yet. On CPU, expect each turn to be much slower.

## Model flags

| Flag | Environment variable | Default |
| --- | --- | --- |
| `--backend` | `OPSLLAMA_BACKEND` | `ollama`; also `vllm` or `llamacpp` |
| `--llm-host` | `OPSLLAMA_LLM_HOST` | `http://localhost:8000` for `vllm`, `http://localhost:8080` for `llamacpp` |
| `--llm-api-key` | `OPSLLAMA_LLM_API_KEY` | none; Bearer token for vLLM and llama.cpp only (the Ollama backend does not send it) |
| `--model` | `OPSLLAMA_MODEL` | `qwen3.8:27b` |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | `http://localhost:11434` |
| `--num-ctx` | `OPSLLAMA_NUM_CTX` | `131072` (`0` uses the Ollama server default) |
| `--num-predict` | `OPSLLAMA_NUM_PREDICT` | `8192` tokens per turn (`0` uses the server default) |
| `--repeat-penalty` | `OPSLLAMA_REPEAT_PENALTY` | `1.1`; sent to Ollama and llama.cpp, not sent by the vLLM backend |
| `--enable-thinking` | `OPSLLAMA_ENABLE_THINKING` | `false`: thinking is off on tool turns and on for the final report |

How the settings behave on vLLM and llama.cpp:

- `--num-ctx` does not resize the server's context or GPU memory. Set the context on the server (`--max-model-len` for vLLM, `-c` for llama.cpp) and pass the same value here; `opsllama doctor` fails when it is larger than the server's limit.
- `--num-predict`: a positive value is sent as `max_tokens`; `0` leaves the field out so the server default applies.
- `--model` must match an ID from the server's `/v1/models`. llama.cpp uses the model file path unless started with `--alias`.

opsllama talks only to self-hosted Ollama, vLLM or llama.cpp endpoints. Hosted LLM APIs are not supported. If `--ollama-host` or `--llm-host` points at another machine, cluster metadata and redacted logs travel to it over the network; see [Security model](security.md#where-data-goes).

## Memory sizing

The context window costs memory on top of the model weights. Keep both in GPU memory (or unified memory on Apple Silicon); once Ollama spills to system RAM, each turn slows down sharply. These sizes are for Ollama, where `--num-ctx` sets the context the model loads with. On vLLM and llama.cpp, lowering `--num-ctx` does not reduce GPU memory: lower the server context and pass the same value to `--num-ctx`.

- 12B to 27B models at 4-bit: plan for 16 GB to 24 GB, or 24 GB to 32 GB and up with a full 131072-token context.
- Smaller cards on Ollama: lower `--num-ctx` to 65536 or 32768, or use `--num-ctx 0` for the Ollama server default.
- Apple Silicon: MLX builds of a model often run faster than the GGUF equivalent in unified memory.

## Accuracy

Local models can misread an error, miss an upstream cause or connect unrelated warnings. Models around 12B parameters and below are noticeably weaker at multi-step reasoning. The final report keeps direct tool observations (`evidence`, checked against the tools that actually ran) apart from unconfirmed `hypotheses`, each with a `confirm_by` check. Read the cited evidence and confirm open hypotheses before acting, especially before enabling a recovery action.

Turn and tool-call limits (`--max-iterations`, `--max-tool-calls`) default to `0`, unlimited, so a local model can finish a thorough check. Runs are still bounded by `--max-repeated-calls` (3), `--max-duration` (15m), byte caps and context summarization.

## Tested models

Three trials per scenario (`N=3`) across five core Kubernetes scenarios (CrashLoop/OOM, Pending scheduling, 503 endpoints, node memory pressure evictions, GPU exhaustion) plus three paired zero-endpoint evidence-sufficiency runs (`24` runs per model) at `--num-ctx 131072`. Measured on `AMD Ryzen 9 9950X3D` (32 vCPUs), `2x NVIDIA GeForce RTX 5060 Ti` (`31.9 GiB` VRAM), `93 GiB` RAM, Ollama `0.40.21`. Reproduce locally with `./scripts/bench-models.sh`; see the [2026-12-11 benchmark report](benchmarks/2026-12-11.md) for model digests and per-scenario distributions. Results vary with hardware.

| Model | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint (open / missing) | 5-case runtime (median [min–max]) | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `qwen4:35b-a3b-q4_K_M` | `15 / 15` | `14 / 15` | `0` | `6/6` open · `3/3` missing | `110.67s [103.31–148.59s]` | Passed all core and paired sufficiency checks; requires Ollama >= 0.40.21 |
| `qwen3.8:27b` | `15 / 15` | `14 / 15` | `1` | `5/6` open · `3/3` missing | `194.93s [168.77–196.40s]` | Default `--model`; inspects Helm values on sufficient zero-endpoint checks |
| `gemma4:26b` | `15 / 15` | `15 / 15` | `0` | `6/6` open · `0/3` missing | `59.34s [55.94–98.62s]` | Fastest on core scenarios; on the sufficient missing-workload case it stayed `inconclusive` in 2 of 3 runs and named a different cause in the third, without inspecting Helm releases |
| `gemma4:12b-it-q8_0` | `10 / 15` | `15 / 15` | `0` | `6/6` open · `0/3` missing | `373.03s [306.04–382.53s]` | Smaller 12B footprint; slower per turn and missed 5 core runs via schema validation |
| `o11y-1-flash:q8_0` | `12 / 15` | `14 / 15` | `0` | `5/6` open · `3/3` missing | `1060.43s [946.92–1135.51s]` | Grafana's SRE fine-tune of Qwen3.8-27B ([official Q8_0 GGUF](https://huggingface.co/grafanalabs/o11y-1-flash-gguf), imported with the `qwen3.8` renderer). Three of its 24 trials (two core) were 5-minute timeouts from running Q8 with a 131072 context beyond 32 GB VRAM; the third core miss finished and ended `inconclusive`. 20/21 finished trials passed, finding the cause where the evidence allowed it and keeping it open where it did not |

## Newer models (2026-12-23)

Another benchmark round with 4-bit models only, keeping the same eight scenarios and three runs per scenario (`N=3`, `24` runs per model) on the same two-GPU workstation (`2x NVIDIA GeForce RTX 5060 Ti`, `31.9 GiB` combined VRAM), with Ollama `0.40.25` and opsllama `1.1.0`. The evidence-scoring checks changed compared with the `2026-12-11` baseline (`opsllama 1.0.3`, Ollama `0.40.21`), so treat comparisons across rounds as indicative. Failed trials remain in the reported totals.

`GPU memory in use` is the total across both cards while the model was loaded, measured with `nvidia-smi`, and includes about `2–4.5 GiB` already used by the desktop. `/api/ps size_vram` is Ollama's own reported field from the captured `/api/ps` response for each model, which under-reports several newer architectures—use device-level `nvidia-smi` measurements when sizing hardware. Full results: [benchmarks/2026-12-23.md](benchmarks/2026-12-23.md), [benchmarks/2026-12-23-32k.md](benchmarks/2026-12-23-32k.md) and [benchmarks/2026-12-23-small-models.md](benchmarks/2026-12-23-small-models.md).

| Model | Quantization | Context | GPU memory in use (`nvidia-smi`) | `/api/ps size_vram` | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint (open / missing) | 5-case runtime (median [min–max]) | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `muse-glimmer-1.5` | `Q4_K_S` | `131072` | `24.3 GiB` | `3.7 GiB` (`4002477505` B) | `15 / 15` | `15 / 15` | `0` | `5/6` open · `3/3` missing | `142.18s [126.36–148.37s]` | 27.9B dense. Found the cause in every core run and passed the sufficient missing-workload case in all three |
| `inkling-2-mini` | `IQ4_NL` | `32768` | `23.6 GiB` | `1.8 GiB` (`1943892129` B) | `13 / 15` | `15 / 15` | `0` | `5/6` open · `3/3` missing | `297.61s [244.94–321.21s]` | 26.1B mixture of experts. On our two-GPU setup (`31.9 GiB` combined), completed at `32768` tokens; attempts at `65536` and `131072` ran out of GPU memory. Two of three `service-5xx-endpoints` runs ended `inconclusive` |
| `nemotron-3.5-lightning` | `Q4_K_M` | `131072` | `27.5 GiB` | `24.7 GiB` (`26498354377` B) | `13 / 15` | `8 / 15` | `0` | `3/6` open · `0/3` missing | `89.24s [77.55–89.41s]` | 32.9B mixture of experts. Fastest of the larger new models on the core scenarios; skipped the runbook in 7 of 15 core runs. One run hit an Ollama tool-call parse error |
| `nemotron-3-nano` | `Q4_K_M` | `131072` | `28.0 GiB` | `24.4 GiB` (`26205696816` B) | `12 / 15` | `12 / 15` | `0` | `3/6` open · `0/3` missing | `137.02s [112.45–215.22s]` | The `latest` tag is a 31.6B mixture of experts, not the 4B model. Three runs hit Ollama tool-call parse errors |
| `gemma4:12b` | `Q4_K_M` | `131072` | `22.6 GiB` | `6.6 GiB` (`7109083133` B) | `9 / 15` | `15 / 15` | `0` | `5/6` open · `0/3` missing | `181.71s [168.93–193.82s]` | The 4-bit tag; completed the core suite in about half the time of the earlier Q8 run (`373.03s`). Two runs failed `final_report` argument repair |

Smaller models at `--num-ctx 32768`:

| Model | Quantization | GPU memory in use (`nvidia-smi`) | `/api/ps size_vram` | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint (open / missing) | 5-case runtime (median [min–max]) | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `nemotron-3.5-bolt:e4b` | `Q4_K_M` | `12.0 GiB` (`7.5 GiB` delta) | `2.9 GiB` (`3125060566` B) | `10 / 15` | `15 / 15` | `0` | `5/6` open · `0/3` missing | `46.42s [30.75–74.29s]` | 7.5B. Fast, but 4 of 24 runs failed `final_report` argument repair |
| `nemotron-3-nano:4b` | `Q4_K_M` | `7.0 GiB` (`2.4 GiB` delta) | `3.2 GiB` (`3457176042` B) | `3 / 15` | `9 / 15` | `0` | `1/6` open · `0/3` missing | `112.42s [68.62–350.88s]` | 4.0B. Given these results, we would not use this build for opsllama triage: 4 tool-call parse errors, and two runs looped for 93 and 113 turns |

## Smaller models for 8 GB GPUs

Same scenarios with `N=3` at a 32768-token context, which is what fits next to the weights on an 8 GB card. Memory is the GPU memory the loaded model took at that context: measured with `nvidia-smi` where marked, otherwise Ollama's `/api/ps` figure, which ran about 0.7 GB low in the `nvidia-smi` cross-check. Full results: [benchmarks/2026-12-11-small-models.md](benchmarks/2026-12-11-small-models.md).

| Model | Memory at 32k | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint (open / missing) | 5-case runtime (median [min–max]) | Fits 8 GB? |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `qwen3.5:9b-q4_K_M` | `7.4 GB` (nvidia-smi) | `14 / 15` | `9 / 15` | `0` | `3/6` open · `2/3` missing | `147.47s [138.21–154.24s]` | Barely: no room left once the desktop takes its share |
| `gemma4:e4b-it-q4_K_M` | `5.3 GB` (nvidia-smi) | `13 / 15` | `8 / 15` | `1` | `5/6` open · `0/3` missing | `47.36s [46.91–52.30s]` | Yes |
| `qwen3.5:4b-q4_K_M` | `4.2 GB` (Ollama) | `14 / 15` | `15 / 15` | `0` | `5/6` open · `1/3` missing | `111.71s [89.35–131.94s]` | Yes: best accuracy for its size |
| `gemma4:e2b-it-q4_K_M` | `3.3 GB` (nvidia-smi) | `10 / 15` | `12 / 15` | `0` | `2/6` open · `0/3` missing | `31.31s [23.64–37.63s]` | Yes; 4 of 24 runs produced an invalid tool call |
| `qwen3.5:2b-q4_K_M` | `2.1 GB` (Ollama) | `4 / 15` | `2 / 15` | `0` | `4/6` open · `0/3` missing | `83.11s [69.12–101.60s]` | Fits, but too weak for triage |
