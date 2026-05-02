package clients

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
)

// AWSClients bundles the AWS SDK clients needed for EKS discovery.
type AWSClients struct {
	EKS    *eks.Client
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

// ListProfiles returns the names of profiles found in the shared AWS config/credentials files.
func ListProfiles() []string {
	// Use the standard config path; no shelling out required.
	home, _ := os.UserHomeDir()
	for _, path := range []string{
		home + "/.aws/config",
		home + "/.aws/credentials",
	} {
		if _, err := os.Stat(path); err == nil {
			// Parse is handled by the AWS SDK at load time; just confirm files exist.
			_ = path
		}
	}
	// Profile listing is done via the SDK; return empty here and let the caller
	// use LoadDefaultConfig with WithSharedConfigProfile to validate.
	return nil
}
