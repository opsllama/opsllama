# Observability

Export traces, metrics and logs from every run to your own collector, and see model latency, tool outcomes and budget use in Grafana.

## Export to OpenTelemetry

Set `--otel-endpoint` to send traces, metrics and structured logs over OTLP (gRPC on 4317 or HTTP on 4318). Logs carry `trace_id`, `span_id` and `run_id`, and each run sets `service.instance.id` to its run ID, so short runs stay separate in Prometheus.

```bash
docker run -d --name lgtm -p 3000:3000 -p 4317:4317 -p 4318:4318 \
  grafana/otel-lgtm:latest

opsllama "Why are pods in sre-demo unhealthy?" --namespace sre-demo \
  --otel-endpoint localhost:4318 --otel-protocol http/protobuf --otel-insecure \
  --log-format json
```

The `grafana/otel-lgtm` image bundles Loki, Grafana, Tempo and Prometheus for local use. Grafana is at `http://localhost:3000` (`admin` / `admin`).

## Metrics

Metric names use the `opsllama.` prefix (`opsllama_` in Prometheus):

- `opsllama.llm_calls` and `opsllama.llm_call_duration`: model calls and their latency.
- `opsllama.llm_eval_count`: tokens generated.
- `opsllama.tool_calls`, `opsllama.tool_call_duration` and `opsllama.tool_output_bytes`: tool usage, latency and output size.
- `opsllama.iterations`: turns per run.
- `opsllama.breaker_trips` and `opsllama.budget_exhausted`: when guards stopped something.

## Grafana dashboard

Import [`deploy/grafana/opsllama-dashboard.json`](../deploy/grafana/opsllama-dashboard.json) for model latency, token generation, context budget use, tool outcomes and audit health, with links from Loki log lines to the matching Tempo trace.
