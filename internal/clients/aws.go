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

package clients

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws"
)

// EKSAPI is the subset of the EKS client used by AWSClients. Declaring it as an
// interface lets callers (notably tests) inject a stub that returns controlled
// responses without depending on AWS SDK endpoint-resolution behaviour.
type EKSAPI interface {
	DescribeCluster(ctx context.Context, in *eks.DescribeClusterInput, optFns ...func(*eks.Options)) (*eks.DescribeClusterOutput, error)
	ListClusters(ctx context.Context, in *eks.ListClustersInput, optFns ...func(*eks.Options)) (*eks.ListClustersOutput, error)
}

// AWSClients bundles the AWS SDK clients needed for EKS discovery.
type AWSClients struct {
	EKS    EKSAPI
	Config aws.Config
}

// NewAWSClients loads AWS config from the shared credential chain and
// constructs the EKS client. Profile and region may be empty strings
// to use SDK defaults.
func NewAWSClients(ctx context.Context, profile, region string) (*AWSClients, error) {
	var opts []func(*config.LoadOptions) error

	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}

	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("aws: load config: %w", err)
	}

	otelaws.AppendMiddlewares(&cfg.APIOptions)

	if cfg.Region == "" {
		return nil, fmt.Errorf("aws: region is required; set --region, AWS_REGION, or configure it in your AWS profile")
	}

	return &AWSClients{
		EKS:    eks.NewFromConfig(cfg),
		Config: cfg,
	}, nil
}

// ListClusters returns all EKS cluster names in the resolved region.
func (a *AWSClients) ListClusters(ctx context.Context) ([]string, error) {
	var names []string
	var nextToken *string
	for {
		out, err := a.EKS.ListClusters(ctx, &eks.ListClustersInput{NextToken: nextToken})
		if err != nil {
			return nil, fmt.Errorf("eks: list clusters: %w", err)
		}
		names = append(names, out.Clusters...)
		if out.NextToken == nil {
			break
		}
		nextToken = out.NextToken
	}
	return names, nil
}

// DescribeCluster returns the EKS cluster details needed to build a kubeconfig.
func (a *AWSClients) DescribeCluster(ctx context.Context, name string) (*eksTypes.Cluster, error) {
	out, err := a.EKS.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(name)})
	if err != nil {
		return nil, fmt.Errorf("eks: describe cluster %q: %w", name, err)
	}
	return out.Cluster, nil
}
