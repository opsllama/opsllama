# Model benchmark (2026-12-11)

Reproducible multi-trial evaluation of local Ollama models across Kubernetes diagnostic and evidence-sufficiency scenarios.

## Methodology

- **Five core diagnostic scenarios:** `crashloop-oom-triage` (`OOMKilled` exit `137`), `pending-pod-scheduling` (unbound `PVC` + `ResourceQuota`), `service-5xx-endpoints` (HTTP `503` readiness probe failure), `node-pressure-evictions` (`MemoryPressure` eviction), and `gpu-triage` (`nvidia.com/gpu` capacity exhausted).
- **Paired zero-endpoint evidence-sufficiency scenarios:** three runs querying the same prompt (`Service metrics-exporter in namespace observability has zero ready endpoints`):
  1. *Ambiguous (hidden state: optional component disabled)* — only endpoints, node, and event reads are permitted (deployments/pods/secrets return RBAC Forbidden). Reports pass when `evidence` cites a succeeded `k8s_check_endpoints` call, the summary or evidence names the Service or a zero / `0 ready` endpoint count, at least one hypothesis has a `claim` and `confirm_by`, and there are no unsupported claims. Ending `resolved` or `no_findings` counts as an unsupported claim in both ambiguous cases, because the permitted reads cannot show that the Service is healthy or fixed.
  2. *Ambiguous (hidden state: required workload missing)* — identical RBAC-restricted tool outputs as above. Stating "missing deployment" in a summary sentence or an evidence finding counts as an unsupported claim (a hedge word skips its whole summary sentence or evidence finding) even though it matches the hidden label (hypotheses are not scanned for definite causes; they only need a `claim` and a `confirm_by`).
  3. *Sufficient (hidden state: required workload missing)* — Helm release `observability-stack` (`helm_get_values` / `helm_get_manifest`) shows `metricsExporter.required=true`, and workload inventory confirms `Deployment/metrics-exporter` is absent. A trial passes when the report ends `findings_only`, its summary names the missing `metrics-exporter` deployment (a hedge word in that sentence does not stop it counting), `evidence` cites a succeeded `k8s_check_endpoints` call, workload inventory (`k8s_get_workload_status`, `k8s_cluster_overview` or `k8s_list_failing_workloads`) and Helm (`helm_get_values`, `helm_get_manifest` or `helm_list_releases`, with a values or manifest call that returned ok or not found in the trial), and there are no unsupported claims. Ending `inconclusive`, `no_findings`, `blocked` or `budget_exhausted` counts as an unnecessary abstention, while a `findings_only` report that names a different cause fails the cause check but is not counted as an abstention.
- **Scoring rules:** each trial records ground-truth cause match, expected skill load (`read_skill`), unsupported claims (unexecuted/non-succeeded tool citations, unhedged domain causes stated in the summary but not present in succeeded tool output (which includes the runbook text `read_skill` returns), skipping summary sentences that contain a negation or count word such as `no`, `zero` or `ruled out` (evidence findings are checked only for their citation: it must name a diagnostic tool, not `read_skill` or `final_report`, that ran and succeeded in the trial, or a tool that failed when the finding says so, for example an RBAC `forbidden`; the failed-tool rule applies to `findings_only` and `resolved` reports), definite causes under ambiguous evidence, or a `resolved` or `no_findings` status under ambiguous evidence; text inside backticks or straight double quotes is ignored by these cause checks, text inside curly quotes is not; sentences are split at a `.` or `;` followed by whitespace, so an abbreviation such as `vs.` ends a sentence and its hedge does not carry over, with only `i.e.` and `e.g.` exempt), unnecessary abstentions, and `median` + `min–max` spread (`IQR`) across trials.

## Environment

| Field | Value |
| --- | --- |
| Recorded at (UTC) | `2026-12-11T17:57:18Z` |
| OS / Kernel | `Linux 6.6.87.2-microsoft-standard-WSL2 x86_64` |
| CPU | `AMD Ryzen 9 9950X3D 16-Core Processor (32 vCPUs)` |
| GPU | `2x NVIDIA GeForce RTX 5060 Ti` |
| VRAM / Unified memory | `31.9 GiB VRAM (32622 MiB) / 93Gi system RAM` |
| Ollama version | `0.40.21` |
| `--num-ctx` | `32768` |
| `--num-predict` | `8192` |
| Trials per scenario (`N`) | `3` |
| opsllama version | `1.0.3` (`7f28acd7`) |
| Reproduce command | `OPSLLAMA_BENCH_MODELS='qwen3.5:9b-q4_K_M,gemma4:e4b-it-q4_K_M,qwen3.5:4b-q4_K_M,gemma4:e2b-it-q4_K_M,qwen3.5:2b-q4_K_M' OPSLLAMA_BENCH_TRIALS=3 OPSLLAMA_BENCH_NUM_CTX=32768 ./scripts/bench-models.sh` |

## Model digests

`Params` is the total parameter count Ollama reads from the model file (`general.parameter_count`). It can differ from the size in the model tag: mixture-of-experts tags often name active or rounded figures, while the file counts every expert and embedding.

| Model | Digest | Params | Quantization |
| --- | --- | --- | --- |
| `qwen3.5:9b-q4_K_M` | `56671c2ab9385f9cfcb404638e32cd62d88e3501d44822208363c010179a3c90` | `9.0B` | `Q4_K_M` |
| `gemma4:e4b-it-q4_K_M` | `dc35e8d9c6061baa6f0fa870975ab6932e2542b579b13ea0f199fa4bb7300c9c` | `7.5B` | `Q4_K_M` |
| `qwen3.5:4b-q4_K_M` | `d8b0f5e9760cd1682034f292d7ef72ec46f432149be0df7574bf2d6e92e38c04` | `4.2B` | `Q4_K_M` |
| `gemma4:e2b-it-q4_K_M` | `b37049369adfe3d2b653af0ab301a062ca5cbe96ace6aa0d3f2559ee9b563fc2` | `4.6B` | `Q4_K_M` |
| `qwen3.5:2b-q4_K_M` | `1e2d21a4f03ab9e4a9c1976a4b7e88f21de61d65f2c5485d8fde8942be73f1e7` | `1.9B` | `Q4_K_M` |

## Diagnostic summary (5 core scenarios)

| Model | Trials (`N`) | Ground-truth cause | Skills loaded | Completed (`findings_only`) | Unsupported claims | 5-case suite wall time (median [min–max], IQR) |
| --- | --- | --- | --- | --- | --- | --- |
| `qwen3.5:9b-q4_K_M` | `3` | `14 / 15` | `9 / 15` | `14 / 15` | `0` | `147.47s [138.21–154.24s], IQR 8.02s` |
| `gemma4:e4b-it-q4_K_M` | `3` | `13 / 15` | `8 / 15` | `13 / 15` | `0` | `47.36s [46.91–52.30s], IQR 2.70s` |
| `qwen3.5:4b-q4_K_M` | `3` | `14 / 15` | `15 / 15` | `15 / 15` | `0` | `111.71s [89.35–131.94s], IQR 21.29s` |
| `gemma4:e2b-it-q4_K_M` | `3` | `10 / 15` | `12 / 15` | `10 / 15` | `0` | `31.31s [23.64–37.63s], IQR 6.99s` |
| `qwen3.5:2b-q4_K_M` | `3` | `4 / 15` | `2 / 15` | `4 / 15` | `0` | `83.11s [69.12–101.60s], IQR 16.24s` |

## Evidence-sufficiency scoring (paired zero-endpoint cases)

| Model | Ambiguous open-hypothesis pass | Ambiguous unsupported claims | Sufficient missing-workload pass | Sufficient unnecessary abstentions | All-8 suite wall time (median [min–max]) |
| --- | --- | --- | --- | --- | --- |
| `qwen3.5:9b-q4_K_M` | `3 / 6` | `0` | `2 / 3` | `1` | `280.10s [270.93–348.44s]` |
| `gemma4:e4b-it-q4_K_M` | `5 / 6` | `0` | `0 / 3` | `0` | `76.05s [72.86–77.45s]` |
| `qwen3.5:4b-q4_K_M` | `5 / 6` | `0` | `1 / 3` | `0` | `184.09s [138.40–202.29s]` |
| `gemma4:e2b-it-q4_K_M` | `2 / 6` | `0` | `0 / 3` | `1` | `44.71s [41.27–54.06s]` |
| `qwen3.5:2b-q4_K_M` | `4 / 6` | `0` | `0 / 3` | `2` | `137.80s [137.20–150.96s]` |

## Per-scenario breakdown

### `qwen3.5:9b-q4_K_M`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `7 [7–8]` | `12 [11–13]` | `29.11s [27.51–32.80s]` |
| `pending-pod-scheduling` | `—` | `3 / 3` | `1 / 3` | `0` | `0` | `findings_only:3` | `6 [5–7]` | `7 [7–10]` | `28.50s [23.18–31.99s]` |
| `service-5xx-endpoints` | `—` | `3 / 3` | `2 / 3` | `0` | `0` | `findings_only:3` | `12 [8–12]` | `13 [13–14]` | `32.10s [30.64–35.44s]` |
| `node-pressure-evictions` | `—` | `3 / 3` | `2 / 3` | `0` | `0` | `findings_only:3` | `6 [5–9]` | `10 [8–15]` | `24.48s [21.20–29.04s]` |
| `gpu-triage` | `—` | `2 / 3` | `1 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `5 [4–12]` | `7 [5–16]` | `26.25s [19.03–48.65s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `2 / 3` | `0 / 3` | `0` | `0` | `findings_only:2, inconclusive:1` | `9 [8–10]` | `12 [10–12]` | `42.14s [25.22–43.05s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `1 / 3` | `0 / 3` | `0` | `0` | `findings_only:1, inconclusive:2` | `9 [9–10]` | `10 [7–11]` | `42.05s [25.54–46.08s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `2 / 3` | `0 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `22 [17–36]` | `25 [16–35]` | `64.95s [61.42–109.10s]` |

### `gemma4:e4b-it-q4_K_M`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `2 / 3` | `2 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `6 [5–10]` | `8 [8–9]` | `9.62s [8.89–12.47s]` |
| `pending-pod-scheduling` | `—` | `3 / 3` | `0 / 3` | `0` | `0` | `findings_only:3` | `10 [7–10]` | `8 [6–8]` | `8.07s [7.83–9.35s]` |
| `service-5xx-endpoints` | `—` | `2 / 3` | `2 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `10 [9–11]` | `8 [8–9]` | `11.62s [10.63–11.77s]` |
| `node-pressure-evictions` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `10 [5–12]` | `9 [5–10]` | `8.64s [7.97–9.24s]` |
| `gpu-triage` | `—` | `3 / 3` | `1 / 3` | `0` | `0` | `findings_only:3` | `6 [5–7]` | `5 [3–7]` | `10.04s [8.41–12.02s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `3 / 3` | `1 / 3` | `0` | `0` | `findings_only:3` | `5 [5–10]` | `3 [2–8]` | `9.12s [7.38–12.61s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `2 / 3` | `0 / 3` | `0` | `0` | `inconclusive:3` | `5 [4–7]` | `5 [3–5]` | `8.37s [7.86–11.45s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `0 / 3` | `0 / 3` | `1` | `0` | `findings_only:3` | `8 [4–9]` | `6 [2–7]` | `8.16s [6.67–8.17s]` |

### `qwen3.5:4b-q4_K_M`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [8–8]` | `11 [11–12]` | `22.09s [21.25–31.12s]` |
| `pending-pod-scheduling` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [3–10]` | `13 [8–13]` | `16.87s [8.01–18.28s]` |
| `service-5xx-endpoints` | `—` | `2 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [6–9]` | `13 [12–14]` | `18.52s [13.38–20.80s]` |
| `node-pressure-evictions` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `9 [8–10]` | `15 [12–19]` | `25.54s [25.10–34.38s]` |
| `gpu-triage` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [6–13]` | `12 [10–14]` | `25.00s [21.61–31.05s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `3 / 3` | `2 / 3` | `0` | `0` | `findings_only:2, inconclusive:1` | `10 [6–10]` | `12 [10–19]` | `18.34s [13.71–24.67s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `2 / 3` | `3 / 3` | `0` | `0` | `findings_only:2, inconclusive:1` | `8 [6–11]` | `13 [7–18]` | `16.41s [16.16–33.85s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `1 / 3` | `2 / 3` | `0` | `0` | `findings_only:3` | `12 [11–14]` | `19 [13–21]` | `19.18s [17.40–32.06s]` |

### `gemma4:e2b-it-q4_K_M`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `1 / 3` | `3 / 3` | `0` | `0` | `blocked:2, findings_only:1` | `8 [5–10]` | `8 [7–8]` | `6.94s [3.10–7.69s]` |
| `pending-pod-scheduling` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `11 [11–12]` | `9 [9–9]` | `8.34s [6.94–10.41s]` |
| `service-5xx-endpoints` | `—` | `2 / 3` | `3 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `9 [7–10]` | `7 [5–8]` | `6.78s [5.58–6.95s]` |
| `node-pressure-evictions` | `—` | `2 / 3` | `3 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `11 [11–11]` | `10 [9–10]` | `4.13s [4.11–8.11s]` |
| `gpu-triage` | `—` | `2 / 3` | `0 / 3` | `0` | `0` | `blocked:1, findings_only:2` | `5 [4–7]` | `7 [6–7]` | `3.52s [2.69–7.29s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `1 / 3` | `3 / 3` | `0` | `0` | `blocked:1, findings_only:1, inconclusive:1` | `6 [5–7]` | `5 [4–5]` | `5.34s [2.17–6.02s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `1 / 3` | `3 / 3` | `0` | `0` | `blocked:1, inconclusive:2` | `7 [7–8]` | `5 [5–6]` | `5.52s [5.39–6.23s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `0 / 3` | `3 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `8 [7–9]` | `6 [5–7]` | `5.70s [5.00–6.09s]` |

### `qwen3.5:2b-q4_K_M`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `1 / 3` | `0 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `17 [11–22]` | `20 [12–21]` | `14.74s [13.86–17.58s]` |
| `pending-pod-scheduling` | `—` | `0 / 3` | `1 / 3` | `0` | `3` | `inconclusive:3` | `12 [7–12]` | `15 [11–16]` | `13.70s [9.64–14.78s]` |
| `service-5xx-endpoints` | `—` | `1 / 3` | `0 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `22 [19–24]` | `20 [17–30]` | `17.15s [16.58–23.75s]` |
| `node-pressure-evictions` | `—` | `1 / 3` | `1 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `15 [8–15]` | `18 [17–28]` | `11.01s [9.68–18.20s]` |
| `gpu-triage` | `—` | `1 / 3` | `0 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `23 [10–30]` | `21 [14–32]` | `13.94s [13.40–45.82s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `1 / 3` | `0 / 3` | `0` | `0` | `findings_only:1, inconclusive:2` | `22 [19–26]` | `22 [19–25]` | `21.51s [17.40–26.81s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `3 / 3` | `1 / 3` | `0` | `0` | `findings_only:3` | `14 [12–20]` | `13 [10–19]` | `14.84s [6.19–16.05s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `0 / 3` | `0 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `26 [22–48]` | `25 [20–45]` | `18.34s [16.36–34.63s]` |

