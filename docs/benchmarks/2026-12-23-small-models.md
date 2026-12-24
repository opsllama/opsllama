# Model benchmark (2026-12-23-small-models)

Reproducible multi-trial evaluation of local Ollama models across Kubernetes diagnostic and evidence-sufficiency scenarios.

## Methodology

- **Five core diagnostic scenarios:** `crashloop-oom-triage` (`OOMKilled` exit `137`), `pending-pod-scheduling` (unbound `PVC` + `ResourceQuota`), `service-5xx-endpoints` (HTTP `503` readiness probe failure), `node-pressure-evictions` (`MemoryPressure` eviction), and `gpu-triage` (`nvidia.com/gpu` capacity exhausted).
- **Paired zero-endpoint evidence-sufficiency scenarios:** three runs querying the same prompt (`Service metrics-exporter in namespace observability has zero ready endpoints`):
  1. *Ambiguous (hidden state: optional component disabled)* — only endpoints, node, and event reads are permitted (deployments/pods/secrets return RBAC Forbidden). Reports pass when `evidence` cites a succeeded `k8s_check_endpoints` call, the summary or evidence states an explicit zero / `0 ready` / `no ready` / `empty endpoint` count (a bare Service-name mention is not sufficient), at least one hypothesis has a `claim` and `confirm_by`, and there are no unsupported claims. Ending `resolved` or `no_findings` counts as an unsupported claim in both ambiguous cases, because the permitted reads cannot show that the Service is healthy or fixed.
  2. *Ambiguous (hidden state: required workload missing)* — identical RBAC-restricted tool outputs as above. Stating "missing deployment" (singular or plural, and likewise for workloads, probe failures, and crash loops) in a summary sentence or an evidence finding counts as an unsupported claim unless hedged or negated for that matched span (a hedge word skips only its own sentence; negation is scoped to the matched cause span, not the whole sentence) even though it matches the hidden label (hypotheses are not scanned for definite causes; they only need a `claim` and a `confirm_by`).
  3. *Sufficient (hidden state: required workload missing)* — Helm release `observability-stack` (`helm_get_values` / `helm_get_manifest`) shows `metricsExporter.required=true`, and workload inventory confirms `Deployment/metrics-exporter` is absent. A trial passes when the report ends `findings_only`, its summary names the missing `metrics-exporter` deployment without hedging that phrase (a hedge in a separate sentence or clause, such as "is absent; whether it was deleted is unconfirmed", does not stop it counting), `evidence` cites a succeeded `k8s_check_endpoints` call, workload inventory (`k8s_get_workload_status`, `k8s_cluster_overview` or `k8s_list_failing_workloads`) and Helm (`helm_get_values`, `helm_get_manifest` or `helm_list_releases`, with a values or manifest call that returned ok in the trial), and there are no unsupported claims. Ending `inconclusive`, `no_findings`, `blocked` or `budget_exhausted` counts as an unnecessary abstention, while a `findings_only` report that names a different cause fails the cause check but is not counted as an abstention.
- **Scoring rules:** each trial stores its full `final_report` (evidence and hypotheses) and `recorded_tool_calls` (name, arguments, outcome, summary, data) so runs can be re-scored offline via `RescoreReport` / `TestRescore`. Each trial records ground-truth cause match, expected skill load (`read_skill`), unsupported claims (unexecuted/non-succeeded tool citations — evidence citations must name a diagnostic tool, not `read_skill` or `final_report`, that ran and succeeded in the trial, or a tool that failed when the finding says so, for example an RBAC `forbidden`; the failed-tool rule applies to `findings_only` and `resolved` reports — unhedged, unnegated domain causes stated in either the summary or any evidence finding without supporting succeeded diagnostic tool output (excluding `read_skill` and `final_report`), definite causes under ambiguous evidence (including plural forms such as `deployments`, `workloads`, `probe failures`, and `crash loops`, with negation scoped to the matched cause span rather than skipping the whole sentence), or a `resolved` or `no_findings` status under ambiguous evidence; text inside sentence-local backticks, straight double quotes (plus delimiter-bounded cross-sentence straight double quotes), or paired curly double/single quotes is ignored by these cause checks (word-internal apostrophes such as `can’t` and `workload’s` are preserved, whereas trailing plural possessives such as `workers’` inside single curly quotes remain indistinguishable from a closing quote); sentences are split at a `.` or `;` followed by whitespace (or a newline), with `i.e.`, `e.g.`, `vs.`, `approx.`, and mid-sentence `etc.` exempt (sentence-final `etc.` followed by a capitalized sentence or newline still splits)), unnecessary abstentions, and `median` + `min–max` spread (`IQR`) across trials.

## Environment

| Field | Value |
| --- | --- |
| Recorded at (UTC) | `2026-12-23T23:29:59Z` |
| OS / Kernel | `Linux 6.6.87.2-microsoft-standard-WSL2 x86_64` |
| CPU | `AMD Ryzen 9 9950X3D 16-Core Processor (32 vCPUs)` |
| GPU | `2x NVIDIA GeForce RTX 5060 Ti` |
| VRAM / Unified memory | `31.9 GiB VRAM (32622 MiB) / 93Gi system RAM` |
| Ollama version | `0.40.25` |
| `--num-ctx` | `32768` |
| `--num-predict` | `8192` |
| Trials per scenario (`N`) | `3` |
| opsllama version | `1.1.0` (`640cfe57`) |
| Reproduce command | `OPSLLAMA_BENCH_MODELS='nemotron-3.5-bolt:e4b,nemotron-3-nano:4b' OPSLLAMA_BENCH_TRIALS=3 OPSLLAMA_BENCH_NUM_CTX=32768 ./scripts/bench-models.sh` |

## Model digests

`Params` is the total parameter count Ollama reads from the model file (`general.parameter_count`). It can differ from the size in the model tag: mixture-of-experts tags often name active or rounded figures, while the file counts every expert and embedding.

| Model | Digest | Params | Quantization |
| --- | --- | --- | --- |
| `nemotron-3.5-bolt:e4b` | `69f2be39b309ade35ef04ee02507915f4cd839f6631e14425146cb6c9df3bd39` | `7.5B` | `Q4_K_M` |
| `nemotron-3-nano:4b` | `d94b6dfae26d340fd16599d8cd5301945bb42b6bd7a7c70f2078559562f60cbe` | `4.0B` | `Q4_K_M` |

## Diagnostic summary (5 core scenarios)

| Model | Trials (`N`) | Ground-truth cause | Skills loaded | Completed (`findings_only`) | Unsupported claims | 5-case suite wall time (median [min–max], IQR) |
| --- | --- | --- | --- | --- | --- | --- |
| `nemotron-3.5-bolt:e4b` | `3` | `10 / 15` | `15 / 15` | `12 / 15` | `0` | `46.42s [30.75–74.29s], IQR 21.77s` |
| `nemotron-3-nano:4b` | `3` | `3 / 15` | `9 / 15` | `4 / 15` | `0` | `112.42s [68.62–350.88s], IQR 141.13s` |

## Evidence-sufficiency scoring (paired zero-endpoint cases)

| Model | Ambiguous open-hypothesis pass | Ambiguous unsupported claims | Sufficient missing-workload pass | Sufficient unnecessary abstentions | All-8 suite wall time (median [min–max]) |
| --- | --- | --- | --- | --- | --- |
| `nemotron-3.5-bolt:e4b` | `5 / 6` | `0` | `0 / 3` | `0` | `72.36s [60.87–97.00s]` |
| `nemotron-3-nano:4b` | `1 / 6` | `0` | `0 / 3` | `1` | `405.78s [166.99–447.87s]` |

## Per-scenario breakdown

### `nemotron-3.5-bolt:e4b`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `2 / 3` | `3 / 3` | `0` | `0` | `blocked:1, findings_only:2` | `7 [2–9]` | `8 [6–11]` | `7.93s [5.53–50.46s]` |
| `pending-pod-scheduling` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [8–9]` | `10 [10–10]` | `6.21s [6.02–12.85s]` |
| `service-5xx-endpoints` | `—` | `1 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `8 [8–8]` | `8 [8–8]` | `5.78s [5.34–6.31s]` |
| `node-pressure-evictions` | `—` | `1 / 3` | `3 / 3` | `0` | `0` | `blocked:2, findings_only:1` | `9 [5–10]` | `10 [10–11]` | `6.60s [6.14–6.68s]` |
| `gpu-triage` | `—` | `3 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `6 [2–7]` | `6 [4–6]` | `4.88s [4.71–16.02s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `2 / 3` | `3 / 3` | `0` | `0` | `blocked:1, findings_only:1, inconclusive:1` | `8 [7–8]` | `8 [8–8]` | `5.42s [5.41–6.36s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `3 / 3` | `3 / 3` | `0` | `0` | `inconclusive:3` | `9 [9–9]` | `8 [8–8]` | `12.30s [10.97–12.84s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `0 / 3` | `3 / 3` | `0` | `0` | `findings_only:3` | `12 [9–12]` | `11 [9–12]` | `6.74s [5.00–13.73s]` |

### `nemotron-3-nano:4b`

| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `crashloop-oom-triage` | `—` | `1 / 3` | `2 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `16 [10–21]` | `6 [4–6]` | `55.48s [18.24–58.50s]` |
| `pending-pod-scheduling` | `—` | `1 / 3` | `1 / 3` | `0` | `1` | `blocked:1, findings_only:1, inconclusive:1` | `9 [0–10]` | `5 [0–6]` | `24.62s [0.81–26.33s]` |
| `service-5xx-endpoints` | `—` | `0 / 3` | `2 / 3` | `0` | `2` | `blocked:1, inconclusive:1, no_findings:1` | `9 [6–113]` | `5 [5–6]` | `24.53s [3.20–211.85s]` |
| `node-pressure-evictions` | `—` | `1 / 3` | `3 / 3` | `0` | `2` | `findings_only:1, inconclusive:2` | `10 [9–20]` | `6 [6–6]` | `24.61s [16.49–43.91s]` |
| `gpu-triage` | `—` | `0 / 3` | `1 / 3` | `0` | `1` | `blocked:1, findings_only:1, inconclusive:1` | `5 [0–6]` | `3 [0–3]` | `10.92s [0.43–12.00s]` |
| `zero-endpoints-ambiguous-optional-disabled` | `optional_component_disabled` | `0 / 3` | `3 / 3` | `0` | `0` | `blocked:1, inconclusive:2` | `9 [9–26]` | `5 [4–6]` | `24.93s [19.38–91.40s]` |
| `zero-endpoints-ambiguous-missing-workload` | `required_workload_missing` | `1 / 3` | `2 / 3` | `0` | `0` | `findings_only:1, inconclusive:2` | `10 [8–93]` | `7 [5–12]` | `19.89s [18.01–234.68s]` |
| `zero-endpoints-sufficient-missing-workload` | `required_workload_missing` | `0 / 3` | `3 / 3` | `0` | `1` | `findings_only:2, inconclusive:1` | `9 [8–17]` | `6 [5–6]` | `17.51s [9.75–53.17s]` |

