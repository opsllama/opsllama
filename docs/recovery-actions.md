# Recovery actions

The only tools that change anything: rollout restart, rollout undo and Helm rollback. Each is off by default and can only touch namespaces you name.

## What can be enabled

- `--enable-rollout-restart`: `k8s_rollout_restart` patches the pod template to trigger a rolling restart of a Deployment, DaemonSet or StatefulSet. It also enables `k8s_watch_rollout_status` and `k8s_poll_operation` to follow the rollout.
- `--enable-rollout-undo`: `k8s_rollout_undo` rolls a workload back to its previous revision or a specific one.
- `--enable-helm-rollback`: `helm_rollback` rolls a Helm release back to an earlier revision. Add `--enable-helm-rollback-delete-stale` to also delete resources that are not in the target revision.

## Write scope fails closed

Write tools may only act in the union of `--namespace` and `--write-namespaces`. If neither is set, every write is refused before any API call is made. The check runs inside opsllama, so it holds even if the Kubernetes identity has broader rights; pair it with the namespace-scoped recovery Role for defense in depth.

```bash
# Restarts allowed only in payments
opsllama "Restart the stuck payments workers" \
  --namespace payments --enable-rollout-restart

# Helm rollbacks allowed only in billing and staging
opsllama "Roll back the broken billing release" \
  --write-namespaces billing,staging --enable-helm-rollback
```

## Review before enabling

Run read-only first, check the cited evidence, then enable the one action you need for the namespace you need. Local models can be wrong, and a restart or rollback is a real change to production. Every write is recorded in the audit trail with its target and outcome.
