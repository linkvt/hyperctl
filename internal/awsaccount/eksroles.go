package awsaccount

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
)

// EKSRoleARNs are the IAM roles of an EKS cluster.
type EKSRoleARNs struct {
	// Cluster is assumed by the control plane.
	Cluster string
	// Node is assumed by the nodes Auto Mode starts.
	Node string
}

// eksRole describes an IAM role of an EKS cluster by the suffix of its name.
type eksRole struct {
	suffix      string
	trustPolicy string
	policies    []string
}

var (
	eksClusterRole = eksRole{
		suffix:      "-eks-cluster",
		trustPolicy: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"eks.amazonaws.com"},"Action":["sts:AssumeRole","sts:TagSession"]}]}`,
		policies: []string{
			"AmazonEKSClusterPolicy",
			"AmazonEKSComputePolicy",
			"AmazonEKSBlockStoragePolicyV2",
			"AmazonEKSLoadBalancingPolicy",
			"AmazonEKSNetworkingPolicy",
		},
	}
	eksNodeRole = eksRole{
		suffix:      "-eks-node",
		trustPolicy: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ec2.amazonaws.com"},"Action":["sts:AssumeRole"]}]}`,
		policies: []string{
			"AmazonEKSWorkerNodeMinimalPolicy",
			"AmazonEC2ContainerRegistryPullOnly",
		},
	}
)

const managedPolicyARNPrefix = "arn:aws:iam::aws:policy/"

// EnsureEKSRoles creates the IAM roles of an EKS cluster with Auto Mode, or
// completes them if an earlier run was interrupted.
func (a *Account) EnsureEKSRoles(ctx context.Context, name string) (EKSRoleARNs, error) {
	clusterARN, err := a.ensureRole(ctx, name+eksClusterRole.suffix, eksClusterRole)
	if err != nil {
		return EKSRoleARNs{}, err
	}
	nodeARN, err := a.ensureRole(ctx, name+eksNodeRole.suffix, eksNodeRole)
	if err != nil {
		return EKSRoleARNs{}, err
	}
	return EKSRoleARNs{Cluster: clusterARN, Node: nodeARN}, nil
}

// DeleteEKSRoles deletes the IAM roles of an EKS cluster. Roles that don't
// exist are skipped.
func (a *Account) DeleteEKSRoles(ctx context.Context, name string) error {
	for _, role := range []eksRole{eksClusterRole, eksNodeRole} {
		if err := a.deleteRole(ctx, name+role.suffix); err != nil {
			return err
		}
	}
	return nil
}

func (a *Account) ensureRole(ctx context.Context, roleName string, role eksRole) (string, error) {
	var arn string
	out, err := a.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(roleName)})
	if _, ok := errors.AsType[*iamtypes.NoSuchEntityException](err); ok {
		created, err := a.iam.CreateRole(ctx, &iam.CreateRoleInput{
			RoleName:                 aws.String(roleName),
			AssumeRolePolicyDocument: aws.String(role.trustPolicy),
		})
		if err != nil {
			return "", fmt.Errorf("creating role %s: %w", roleName, err)
		}
		arn = aws.ToString(created.Role.Arn)
	} else if err != nil {
		return "", fmt.Errorf("getting role %s: %w", roleName, err)
	} else {
		arn = aws.ToString(out.Role.Arn)
	}
	for _, policy := range role.policies {
		_, err := a.iam.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
			RoleName:  aws.String(roleName),
			PolicyArn: aws.String(managedPolicyARNPrefix + policy),
		})
		if err != nil {
			return "", fmt.Errorf("attaching policy %s to role %s: %w", policy, roleName, err)
		}
	}
	return arn, nil
}

// deleteRole deletes a role after detaching its managed policies and removing
// it from its instance profiles.
func (a *Account) deleteRole(ctx context.Context, roleName string) error {
	role := aws.String(roleName)
	policies, err := a.iam.ListAttachedRolePolicies(ctx, &iam.ListAttachedRolePoliciesInput{RoleName: role})
	if _, ok := errors.AsType[*iamtypes.NoSuchEntityException](err); ok {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing policies of role %s: %w", roleName, err)
	}
	for _, policy := range policies.AttachedPolicies {
		if _, err := a.iam.DetachRolePolicy(ctx, &iam.DetachRolePolicyInput{RoleName: role, PolicyArn: policy.PolicyArn}); err != nil {
			return fmt.Errorf("detaching policy %s from role %s: %w", aws.ToString(policy.PolicyName), roleName, err)
		}
	}
	profiles, err := a.iam.ListInstanceProfilesForRole(ctx, &iam.ListInstanceProfilesForRoleInput{RoleName: role})
	if err != nil {
		return fmt.Errorf("listing instance profiles of role %s: %w", roleName, err)
	}
	for _, profile := range profiles.InstanceProfiles {
		if _, err := a.iam.RemoveRoleFromInstanceProfile(ctx, &iam.RemoveRoleFromInstanceProfileInput{RoleName: role, InstanceProfileName: profile.InstanceProfileName}); err != nil {
			return fmt.Errorf("removing role %s from instance profile %s: %w", roleName, aws.ToString(profile.InstanceProfileName), err)
		}
	}
	_, err = a.iam.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: role})
	if _, ok := errors.AsType[*iamtypes.NoSuchEntityException](err); ok {
		return nil
	}
	if err != nil {
		return fmt.Errorf("deleting role %s: %w", roleName, err)
	}
	return nil
}
