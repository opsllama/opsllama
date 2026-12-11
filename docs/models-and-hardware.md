<!-- Generated from the opsllama.ai docs content. Edit the website data and regenerate. -->

# Models and hardware

Which Ollama models work, how much memory they need at a given context size, and what to expect from smaller models.

## Any tool-calling model

opsllama works with any Ollama model that supports tool calling; pass its tag to `--model`. The tested models below are examples, not a requirement. Larger models chain evidence across logs, metrics and events more reliably; smaller ones are faster and fit on more hardware.

## Memory sizing

The context window costs memory on top of the model weights. Keep both in GPU memory (or unified memory on Apple Silicon); once Ollama spills to system RAM, each turn slows down sharply.

- 12B to 27B models at 4-bit: plan for 16 GB to 24 GB, or 24 GB to 32 GB and up with a full 131072-token context.
- Smaller cards: lower `--num-ctx` to 65536 or 32768, or use `--num-ctx 0` for the Ollama server default.
- Apple Silicon: MLX builds of a model often run faster than the GGUF equivalent in unified memory.

## Accuracy

Local models can misread an error, miss an upstream cause or connect unrelated warnings. Models around 12B parameters and below are noticeably weaker at multi-step reasoning. Check the cited evidence before acting, especially before enabling a recovery action.

## Tested models

Three trials per scenario (`N=3`) across five core Kubernetes scenarios (CrashLoop/OOM, Pending scheduling, 503 endpoints, node memory pressure evictions, GPU exhaustion) plus three paired zero-endpoint evidence-sufficiency runs (`24` runs per model) at `--num-ctx 131072`. Measured on `AMD Ryzen 9 9950X3D` (32 vCPUs), `2x NVIDIA GeForce RTX 5060 Ti` (`31.9 GiB` VRAM), `93 GiB` RAM, Ollama `0.40.21`. Reproduce locally with `./scripts/bench-models.sh`; see the [2026-12-11 benchmark report](benchmarks/2026-12-11.md) for model digests and per-scenario distributions. Results vary with hardware.

| Model | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint (open / missing) | 5-case runtime (median [min–max]) | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `qwen4:35b-a3b-q4_K_M` | `15 / 15` | `14 / 15` | `0` | `6/6` open · `3/3` missing | `110.67s [103.31–148.59s]` | Passed all core and paired sufficiency checks; requires Ollama >= 0.40.21 |
| `qwen3.8:27b` | `15 / 15` | `14 / 15` | `1` | `5/6` open · `3/3` missing | `194.93s [168.77–196.40s]` | Default `--model` suggestion; inspects Helm values on sufficient zero-endpoint checks |
| `gemma4:26b` | `15 / 15` | `15 / 15` | `0` | `6/6` open · `0/3` missing | `59.34s [55.94–98.62s]` | Fastest on core scenarios; on the sufficient missing-workload case it stayed `inconclusive` in 2 of 3 runs and named a different cause in the third, without inspecting Helm releases |
| `gemma4:12b-it-q8_0` | `10 / 15` | `15 / 15` | `0` | `6/6` open · `0/3` missing | `373.03s [306.04–382.53s]` | Smaller 12B footprint; slower per turn and missed 5 core runs via schema validation |
