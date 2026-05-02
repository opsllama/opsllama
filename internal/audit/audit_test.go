package audit_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thiago-gonzaga/sre-agent/internal/audit"
)

func TestWriter_EmitsJSONL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")

	w, err := audit.NewWriter(path)
	require.NoError(t, err)

	w.Emit(audit.Event{
		Action:    "k8s_rollout_restart",
		Cluster:   "prod",
		Namespace: "payments",
		Kind:      "Deployment",
		Name:      "checkout-api",
		Outcome:   "ok",
	})
	require.NoError(t, w.Close())

	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 1)

	var ev audit.Event
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &ev))
	assert.Equal(t, "k8s_rollout_restart", ev.Action)
	assert.Equal(t, "prod", ev.Cluster)
	assert.Equal(t, "ok", ev.Outcome)
	assert.False(t, ev.Timestamp.IsZero())
}

func TestWriter_NoFile(t *testing.T) {
	// Without a file path, Write only goes to stderr — no error
	w, err := audit.NewWriter("")
	require.NoError(t, err)
	w.Emit(audit.Event{Action: "test", Outcome: "ok"})
	require.NoError(t, w.Close())
}
