package k8s

// JSON Schema property and object fragments shared across k8s tools.
// Schemas exposed to the model are unchanged — only centralised here for Sonar duplication.

const (
	schemaPropNamespaceRequired = `{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"}`
	schemaPropNamespaceOptional = `{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"}`
	schemaPropDNS1123Name       = `{"type":"string","minLength":1,"maxLength":253}`
	schemaPropWorkloadKind      = `{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]}` //nolint:gosec // G101: JSON schema fragment, not credentials

	schemaWorkloadRefRequired = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"kind":` + schemaPropWorkloadKind + `,
			"name":` + schemaPropDNS1123Name + `
		},
		"required":["namespace","kind","name"]
	}`

	schemaNamespaceNameRequired = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceRequired + `,"name":` + schemaPropDNS1123Name + `},"required":["namespace","name"]}`

	schemaListUnhealthyPods = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty string means all namespaces","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"limit":{"type":"integer","description":"Max number of pods to return (default 50)","minimum":1,"maximum":500}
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
			"limit":{"type":"integer","description":"Max results (default 50)","minimum":1,"maximum":500}
		},
		"required":[]
	}`

	schemaGetPodEvents = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"pod":` + schemaPropDNS1123Name + `,
			"limit":{"type":"integer","description":"Max events (default 30)","minimum":1,"maximum":200}
		},
		"required":["namespace","pod"]
	}`

	schemaListWarningEvents = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceOptional + `,
			"limit":{"type":"integer","description":"Max events (default 50)","minimum":1,"maximum":200}
		},
		"required":[]
	}`

	schemaGetPodRestartEvidence = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":` + schemaPropNamespaceRequired + `,
			"pod":` + schemaPropDNS1123Name + `,
			"container":{"type":"string","description":"Container name (defaults to first container)","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"}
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
			"previous":{"type":"boolean","description":"Fetch previous terminated container logs"}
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
			"poll_interval_seconds":{"type":"integer","description":"Poll interval in seconds (default 5)","minimum":1,"maximum":60}
		},
		"required":["namespace","kind","name"]
	}`

	schemaTopPods = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `,"limit":{"type":"integer","minimum":1,"maximum":500}},"required":[]}`

	schemaOptionalNamespaceOnly = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `},"required":[]}`

	schemaClusterOverview = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `},"required":[]}`

	schemaCheckEndpoints = `{"type":"object","additionalProperties":false,"properties":{"namespace":` + schemaPropNamespaceOptional + `,"service":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Service name. If provided, returns full endpoint detail for that service only. Omit or leave empty to list all services with zero ready endpoints."}},"required":[]}`

	schemaListFailingWorkloads = `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty = all namespaces","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"limit":{"type":"integer","description":"Max number of workloads to return (default 50)","minimum":1,"maximum":500}
		},
		"required":[]
	}`
)
