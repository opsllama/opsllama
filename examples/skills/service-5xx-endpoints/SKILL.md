---
name: service-5xx-endpoints
description: Triage Kubernetes Service 502/503/504 errors, empty EndpointSlices, selector or port mismatches, and readiness probe failures
---
# Service 5xx & Empty Endpoints Triage Runbook

Follow this order when diagnosing 502/503/504 responses, dropped traffic, or broken Service routing:

1. **Verify Service endpoints & owning workload**
   - Call `k8s_check_endpoints` (scoped to `namespace`) to see whether target Services have ready backend addresses or empty `EndpointSlices` / `Endpoints`.
   - Before reporting an empty Service as a fault or "traffic blackhole", check whether a backing workload is expected:
     - Call `k8s_get_workload_status` and `k8s_list_failing_workloads` for an owning Deployment, StatefulSet, or DaemonSet, and inspect selector labels (`k8s_check_endpoints` / pod labels).
     - When Helm tools or release metadata are available, check `helm_list_releases` / `helm_get_release` to see if the Service belongs to an optional or disabled chart component.
     - If no backing workload exists and Helm/chart values were not inspected, report the empty endpoints as an observed fact in `evidence` and move any suspected fault into `hypotheses` with a concrete `confirm_by` check.

2. **Inspect backing pods for selector, port, or probe failures**
   - Call `k8s_list_unhealthy_pods`, `k8s_get_pod`, `k8s_get_pod_events`, and `k8s_get_pod_logs`:
     - Verify pod labels match the Service `selector` and container `ports` match the Service `targetPort`.
     - Look for failing `readinessProbe` events (`Unhealthy`) removing otherwise running pods from endpoints.

3. **Correlate AWS ELB health & 5xx metrics (when `--enable-elbv2` / AWS tools are set)**
   - Call `elbv2_describe_target_group_health` to confirm target registration and health-check status.
   - Query `elbv2_get_5xx_metric` and `elbv2_get_latency_metric` to isolate target vs load-balancer 5xx bursts.
