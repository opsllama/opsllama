// Package clients constructs AWS EKS and Kubernetes API clients. Kubeconfig
// loading enforces safety rules (no exec plugins, no auth-provider, no
// proxy-url). EKS authentication uses an in-process STS presign token so
// --profile and --region are honoured consistently.
package clients
