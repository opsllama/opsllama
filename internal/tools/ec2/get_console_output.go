// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ec2

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// GetConsoleOutputArgs holds the arguments for ec2_get_console_output.
type GetConsoleOutputArgs struct {
	InstanceID string `json:"instance_id"`
}

// GetConsoleOutputTool implements ec2_get_console_output.
type GetConsoleOutputTool struct{}

// Name returns the tool identifier.
func (GetConsoleOutputTool) Name() string { return "ec2_get_console_output" }

// Description returns a short summary for the model.
func (GetConsoleOutputTool) Description() string {
	return "Get the latest console/system-log output for an EC2 instance: useful for kernel panics, OOM kills, filesystem corruption, and cloud-init failures. Output is scrubbed of secrets and hard-capped (the most recent ~16KB are kept). Read-only. Requires --enable-ec2."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetConsoleOutputTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"instance_id":{"type":"string","description":"EC2 instance ID, e.g. 'i-0123456789abcdef0'","minLength":1,"maxLength":64}
		},
		"required":["instance_id"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetConsoleOutputTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetConsoleOutputArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	id, env := validateInstanceID(a.InstanceID)
	if env != nil {
		return nil, env
	}
	a.InstanceID = id
	return a, nil
}

type consoleInfo struct {
	InstanceID string `json:"instance_id"`
	Timestamp  string `json:"timestamp,omitempty"`
	Output     string `json:"output"`
	Capped     bool   `json:"capped"`
}

// Execute runs the tool and returns an envelope.
func (GetConsoleOutputTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireEC2(deps, "ec2_get_console_output")
	if env != nil {
		return *env, nil
	}
	a := args.(GetConsoleOutputArgs)

	res, err := withEC2Breaker(deps, func() (any, error) {
		return cl.GetConsoleOutput(ctx, &awsec2.GetConsoleOutputInput{
			InstanceId: aws.String(a.InstanceID),
			Latest:     aws.Bool(true),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "EC2 GetConsoleOutput failed")
	}
	out := res.(*awsec2.GetConsoleOutputOutput)

	raw := aws.ToString(out.Output)
	if raw == "" {
		return tools.Envelope{
			Outcome:   tools.OutcomeOK,
			Summary:   fmt.Sprintf("No console output available yet for %q (the instance may have just started)", tools.ScrubRedact(a.InstanceID)),
			NextTools: []string{"ec2_get_instance_status", "ec2_describe_instance"},
		}, nil
	}

	// The API returns base64-encoded text. Decode best-effort; if decoding fails
	// (already-decoded or malformed), fall back to the raw string so we never lose
	// the signal.
	decoded := raw
	if b, derr := base64.StdEncoding.DecodeString(raw); derr == nil {
		decoded = string(b)
	}

	// Scrub secrets BEFORE capping so redaction sees the full text, then hard-cap
	// to the most recent bytes (boot/crash signal lives at the tail).
	scrubbed := tools.ScrubRedact(decoded)
	capped, wasCapped := capTail(scrubbed, maxConsoleOutputBytes)

	info := consoleInfo{
		InstanceID: aws.ToString(out.InstanceId),
		Output:     capped,
		Capped:     wasCapped,
	}
	if info.InstanceID == "" {
		info.InstanceID = a.InstanceID
	}
	if out.Timestamp != nil {
		info.Timestamp = out.Timestamp.UTC().Format("2006-01-02T15:04:05Z07:00")
	}

	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Console output for %q: %d byte(s)", tools.ScrubRedact(info.InstanceID), len(capped))
	if wasCapped {
		summary += " (hard-capped to the most recent 16KB)"
	}
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated || wasCapped,
		NextTools: []string{"ec2_get_instance_status", "ec2_get_metrics"},
	}, nil
}

// capTail returns the last maxBytes bytes of s (respecting UTF-8 boundaries as
// far as practical) and reports whether truncation occurred. The tail is kept
// because boot failures and crash traces surface at the end of the log.
func capTail(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	tail := s[len(s)-maxBytes:]
	// Drop a leading partial line so the output starts on a clean boundary.
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 && idx < len(tail)-1 {
		tail = tail[idx+1:]
	}
	return "...[earlier output truncated]...\n" + tail, true
}
