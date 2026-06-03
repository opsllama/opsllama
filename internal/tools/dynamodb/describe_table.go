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

package dynamodb

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeTableTool implements dynamodb_describe_table.
type DescribeTableTool struct{}

// Name returns the tool identifier.
func (DescribeTableTool) Name() string { return "dynamodb_describe_table" }

// Description returns a short summary for the model.
func (DescribeTableTool) Description() string {
	return "Describe a DynamoDB table's status, key schema, GSIs (+ status, capacity mode, provisioned throughput), billing mode, provisioned capacity, and TTL status. Read-only. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeTableTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"table_name":{"type":"string","description":"The name of the DynamoDB table","minLength":1,"maxLength":255}
		},
		"required":["table_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeTableTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	args, errEnv := ValidateDescribeTableArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	return *args, nil
}

type keySchemaElement struct {
	AttributeName string `json:"attribute_name"`
	KeyType       string `json:"key_type"`
}

type provisionedThroughput struct {
	ReadCapacityUnits  int64 `json:"read_capacity_units"`
	WriteCapacityUnits int64 `json:"write_capacity_units"`
}

type gsiDescription struct {
	IndexName             string                 `json:"index_name"`
	IndexStatus           string                 `json:"index_status"`
	KeySchema             []keySchemaElement     `json:"key_schema"`
	ProvisionedThroughput *provisionedThroughput `json:"provisioned_throughput,omitempty"`
}

type tableDetails struct {
	TableName              string                 `json:"table_name"`
	TableStatus            string                 `json:"table_status"`
	KeySchema              []keySchemaElement     `json:"key_schema"`
	BillingMode            string                 `json:"billing_mode"`
	ProvisionedThroughput  *provisionedThroughput `json:"provisioned_throughput,omitempty"`
	GlobalSecondaryIndexes []gsiDescription       `json:"global_secondary_indexes,omitempty"`
	TTLStatus              string                 `json:"ttl_status,omitempty"`
	TTLAttributeName       string                 `json:"ttl_attribute_name,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeTableTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	ddb, env := requireDynamoDB(deps, "dynamodb_describe_table")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeTableArgs)

	descRes, err := withDynamoDBBreaker(deps, func() (any, error) {
		return ddb.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(a.TableName)})
	})
	if err != nil {
		return tools.MapExecutionError(err, "DynamoDB DescribeTable failed")
	}
	out := descRes.(*dynamodb.DescribeTableOutput)

	// Fetch TTL status
	ttlRes, err := withDynamoDBBreaker(deps, func() (any, error) {
		return ddb.DescribeTimeToLive(ctx, &dynamodb.DescribeTimeToLiveInput{TableName: aws.String(a.TableName)})
	})
	if err != nil {
		return tools.MapExecutionError(err, "DynamoDB DescribeTimeToLive failed")
	}
	ttlOut := ttlRes.(*dynamodb.DescribeTimeToLiveOutput)
	ttlStatus := "UNKNOWN"
	ttlAttr := ""
	if ttlOut.TimeToLiveDescription != nil {
		ttlStatus = string(ttlOut.TimeToLiveDescription.TimeToLiveStatus)
		ttlAttr = aws.ToString(ttlOut.TimeToLiveDescription.AttributeName)
	}

	tbl := out.Table
	if tbl == nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "DynamoDB DescribeTable returned empty table details"}, nil
	}

	details := tableDetails{
		TableName:   aws.ToString(tbl.TableName),
		TableStatus: string(tbl.TableStatus),
		TTLStatus:   ttlStatus,
	}

	if ttlAttr != "" {
		details.TTLAttributeName = ttlAttr
	}

	details.KeySchema = parseKeySchema(tbl.KeySchema)

	billingMode := "PROVISIONED"
	if tbl.BillingModeSummary != nil && tbl.BillingModeSummary.BillingMode != "" {
		billingMode = string(tbl.BillingModeSummary.BillingMode)
	}
	details.BillingMode = billingMode

	if tbl.ProvisionedThroughput != nil {
		details.ProvisionedThroughput = &provisionedThroughput{
			ReadCapacityUnits:  aws.ToInt64(tbl.ProvisionedThroughput.ReadCapacityUnits),
			WriteCapacityUnits: aws.ToInt64(tbl.ProvisionedThroughput.WriteCapacityUnits),
		}
	}

	details.GlobalSecondaryIndexes = parseGSIs(tbl.GlobalSecondaryIndexes)

	data, truncated := tools.TruncateForModel(details, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Table %s: Status=%s BillingMode=%s", tools.ScrubRedact(details.TableName), details.TableStatus, details.BillingMode)
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics"},
	}, nil
}

func parseKeySchema(schema []ddbtypes.KeySchemaElement) []keySchemaElement {
	var elements []keySchemaElement
	for _, k := range schema {
		elements = append(elements, keySchemaElement{
			AttributeName: aws.ToString(k.AttributeName),
			KeyType:       string(k.KeyType),
		})
	}
	return elements
}

func parseGSIs(indexes []ddbtypes.GlobalSecondaryIndexDescription) []gsiDescription {
	var gsis []gsiDescription
	for _, g := range indexes {
		gsi := gsiDescription{
			IndexName:   aws.ToString(g.IndexName),
			IndexStatus: string(g.IndexStatus),
		}
		gsi.KeySchema = parseKeySchema(g.KeySchema)
		if g.ProvisionedThroughput != nil {
			gsi.ProvisionedThroughput = &provisionedThroughput{
				ReadCapacityUnits:  aws.ToInt64(g.ProvisionedThroughput.ReadCapacityUnits),
				WriteCapacityUnits: aws.ToInt64(g.ProvisionedThroughput.WriteCapacityUnits),
			}
		}
		gsis = append(gsis, gsi)
	}
	return gsis
}
