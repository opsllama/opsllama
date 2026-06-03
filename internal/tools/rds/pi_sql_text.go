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

package rds

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// sqlGroup / sqlStatementDim are the Performance Insights dimension
	// coordinates for retrieving full SQL statement text. The caller supplies
	// the GroupIdentifier (the db.sql.id value) as the sql_id argument.
	sqlGroup        = "db.sql"
	sqlStatementDim = "db.sql.statement"

	maxSQLIDLen = 1024
)

// PISQLTextArgs holds the arguments for rds_pi_sql_text.
type PISQLTextArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	SQLID                string `json:"sql_id"`
}

// PISQLTextTool implements rds_pi_sql_text.
type PISQLTextTool struct{}

// Name returns the tool identifier.
func (PISQLTextTool) Name() string { return "rds_pi_sql_text" }

// Description returns a short summary for the model.
func (PISQLTextTool) Description() string {
	return "Retrieve the full SQL statement text for a Performance Insights SQL ID via GetDimensionKeyDetails (rds_pi_top_sql and rds_pi_db_load truncate it). Pass the db.sql.id value from those tools. Read-only. Requires --enable-rds and Performance Insights enabled on the instance."
}

// Schema returns the JSON Schema for the tool's arguments.
func (PISQLTextTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"RDS DB instance identifier, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"sql_id":{"type":"string","description":"The db.sql.id value returned by rds_pi_top_sql / rds_pi_db_load","minLength":1,"maxLength":1024}
		},
		"required":["db_instance_identifier","sql_id"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (PISQLTextTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a PISQLTextArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	a.SQLID = strings.TrimSpace(a.SQLID)
	if a.DBInstanceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if a.SQLID == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "sql_id is required"}
	}
	if len(a.SQLID) > maxSQLIDLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("sql_id must be ≤%d characters", maxSQLIDLen)}
	}
	return a, nil
}

type sqlDetail struct {
	Dimension string `json:"dimension,omitempty"`
	Status    string `json:"status,omitempty"`
	Statement string `json:"statement,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (PISQLTextTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	const toolName = "rds_pi_sql_text"
	piAPI, env := requirePI(deps, toolName)
	if env != nil {
		return *env, nil
	}
	rdsAPI, env := requireRDS(deps, toolName)
	if env != nil {
		return *env, nil
	}
	a := args.(PISQLTextArgs)

	di, denv, err := resolveDBInstance(ctx, deps, rdsAPI, a.DBInstanceIdentifier)
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribeDBInstances failed")
	}
	if denv != nil {
		return *denv, nil
	}
	if !di.PerformanceInsightsEnabled {
		return piDisabledEnvelope(di), nil
	}
	resourceID, rerr := requirePIResourceID(di)
	if rerr != nil {
		return *rerr, nil
	}

	input := &pi.GetDimensionKeyDetailsInput{
		ServiceType:         pitypes.ServiceTypeRds,
		Identifier:          aws.String(resourceID),
		Group:               aws.String(sqlGroup),
		GroupIdentifier:     aws.String(a.SQLID),
		RequestedDimensions: []string{sqlStatementDim},
	}

	res, err := withPIBreaker(deps, func() (any, error) {
		return piAPI.GetDimensionKeyDetails(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "Performance Insights GetDimensionKeyDetails failed")
	}
	out := res.(*pi.GetDimensionKeyDetailsOutput)

	details := make([]sqlDetail, 0, len(out.Dimensions))
	processing := false
	for _, d := range out.Dimensions {
		if d.Status == pitypes.DetailStatusProcessing {
			processing = true
		}
		details = append(details, sqlDetail{
			Dimension: aws.ToString(d.Dimension),
			Status:    string(d.Status),
			Statement: tools.ScrubRedact(aws.ToString(d.Value)),
		})
	}

	data, truncated := tools.TruncateForModel(details, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("SQL text for %s on %s: %d dimension detail(s)", tools.ScrubRedact(a.SQLID), tools.ScrubRedact(di.Identifier), len(details))
	if processing {
		summary += " (status PROCESSING; statement may be truncated — retry shortly for the full text)"
	}
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		Retryable: processing,
		NextTools: []string{"rds_pi_top_sql", "rds_query_slow_log"},
	}, nil
}
