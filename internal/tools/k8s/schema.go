package k8s

import "strconv"

// JSON Schema property and object fragments shared across k8s tools.
// Schemas exposed to the model are unchanged — only centralised here for Sonar duplication.

const (
	schemaPropNamespaceRequired = `{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"}`
	schemaPropNamespaceOptional = `{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"}`
	schemaPropDNS1123Name       = `{"type":"string","minLength":1,"maxLength":253}`
	schemaPropWorkloadKind      = `{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]}` //nolint:gosec // G101: JSON schema fragment, not credentials
	schemaPropClusterOptional   = `{"type":"string","description":"Cluster name to target; omit to use the primary cluster","maxLength":253,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*)?$"}`

	// minLength:32 = compact no-hyphen form; maxLength:45 = urn:uuid: prefix form.
	// All variants are accepted by uuid.Parse and canonicalized in PollOperationTool.Validate.
	schemaAsyncPoll = `{"type":"object","additionalProperties":false,"properties":{"operation_id":{"type":"string","minLength":32,"maxLength":45}},"required":["operation_id"]}`

	schemaWorkloadRefRequired = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"kind":` + schemaPropWorkloadKind + `,
			"name":` + schemaPropDNS1123Name + `,
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","kind","name"]
	}`

	schemaNamespaceNameRequired = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceRequired + `,"name":` + schemaPropDNS1123Name + `,"cluster":` + schemaPropClusterOptional + `},"required":["namespace","name"]}`
)

var (
	schemaListUnhealthyPods = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty string means all namespaces","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"limit":{"type":"integer","description":"Max number of pods to return (default 50)","minimum":1,"maximum":` + strconv.Itoa(podPageSize) + `},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":[]
	}`

	schemaListRestartedPods = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty = all","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"min_restarts":{"type":"integer","description":"Only include containers with at least this many restarts (default 1)","minimum":1},
			"since_minutes":{"type":"integer","description":"Only include restarts that finished within this many minutes (0 = any time)","minimum":0},
			"limit":{"type":"integer","description":"Max results (default 50)","minimum":1,"maximum":` + strconv.Itoa(podPageSize) + `},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":[]
	}`
)

const (
	schemaGetPodEvents = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"pod":` + schemaPropDNS1123Name + `,
			"limit":{"type":"integer","description":"Max events (default 30)","minimum":1,"maximum":200},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","pod"]
	}`

	schemaListWarningEvents = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceOptional + `,
			"limit":{"type":"integer","description":"Max events (default 50)","minimum":1,"maximum":200},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":[]
	}`

	schemaGetPodRestartEvidence = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"pod":` + schemaPropDNS1123Name + `,
			"container":{"type":"string","description":"Container name (defaults to first container)","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","pod"]
	}`

	schemaGetPodLogs = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"pod":` + schemaPropDNS1123Name + `,
			"container":{"type":"string","description":"Container name; omit for single-container pods","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"tail_lines":{"type":"integer","description":"Number of log lines from the end (default: 100 if omitted)","minimum":1,"maximum":500},
			"since_seconds":{"type":"integer","description":"Seconds of log history to fetch","minimum":1},
			"previous":{"type":"boolean","description":"Fetch previous terminated container logs"},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","pod"]
	}`

	schemaWatchRolloutStatus = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"kind":` + schemaPropWorkloadKind + `,
			"name":` + schemaPropDNS1123Name + `,
			"timeout_seconds":{"type":"integer","description":"Max seconds to wait (default 120, max 300)","minimum":1,"maximum":300},
			"poll_interval_seconds":{"type":"integer","description":"Poll interval in seconds (default 5)","minimum":1,"maximum":60},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","kind","name"]
	}`

	schemaTopPods = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `,"limit":{"type":"integer","minimum":1,"maximum":500},"cluster":` + schemaPropClusterOptional + `},"required":[]}`

	schemaOptionalNamespaceOnly = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `,"cluster":` + schemaPropClusterOptional + `},"required":[]}`

	schemaCheckEndpoints = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `,"service":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Service name. If provided, returns full endpoint detail for that service only. Omit or leave empty to list all services with zero ready endpoints."},"cluster":` + schemaPropClusterOptional + `},"required":[]}`

	schemaListFailingWorkloads = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty = all namespaces","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"limit":{"type":"integer","description":"Max number of workloads to return (default 50)","minimum":1,"maximum":500},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":[]
	}`

	// Node tool schemas (extracted here for cluster-prop injection; previously inline).
	schemaListNodes = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":[]
	}`

	schemaDescribeNode = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"name":` + schemaPropDNS1123Name + `,
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["name"]
	}`

	schemaGetNodeEvents = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"name":` + schemaPropDNS1123Name + `,
			"limit":{"type":"integer","description":"Max events (default 30)","minimum":1,"maximum":200},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["name"]
	}`

	schemaTopNodes = `{"type":"object","additionalProperties":false,"properties":{"cluster":` + schemaPropClusterOptional + `},"required":[]}`

	schemaRolloutUndo = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"kind":` + schemaPropWorkloadKind + `,
			"name":` + schemaPropDNS1123Name + `,
			"revision":{"type":"integer","description":"Target revision to roll back to (0 = previous revision)","minimum":0},
			"cluster":` + schemaPropClusterOptional + `
		},
		"required":["namespace","kind","name"]
	}`
)
