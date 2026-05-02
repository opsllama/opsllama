package k8s

// Common envelope strings shared across tools in this package.
// Centralised here so duplicate string literals don't drift.
const (
	// invalidJSONSummary is the Envelope.Summary returned when a tool's raw
	// JSON arguments cannot be unmarshalled.
	invalidJSONSummary = "invalid JSON"

	// truncatedSuffix is appended to a tool's Summary when its data payload
	// was clipped to fit Limits.MaxToolBytes.
	truncatedSuffix = " (truncated)"
)
