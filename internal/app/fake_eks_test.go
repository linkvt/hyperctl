package app_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/linkvt/hyperctl/internal/awsaccount"
)

// testEKSKubeconfig is the kubeconfig the fake AWS account returns for EKS
// clusters.
const testEKSKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: test-eks
  cluster:
    server: https://ABC.gr7.eu-central-1.eks.amazonaws.com
contexts:
- name: test-eks
  context:
    cluster: test-eks
    user: test-eks
current-context: test-eks
users:
- name: test-eks
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: aws
`

// fakeEKS are the EKS parts of the fake AWS account: networks, roles and
// clusters by the name of the cluster, which exist until they are deleted.
// Like in AWS, a network or roles can only be deleted after their cluster.
type fakeEKS struct {
	networks map[string]awsaccount.EKSNetwork
	roles    map[string]awsaccount.EKSRoleARNs
	clusters map[string]fakeEKSCluster
	// eksOperations are the operations in the order they ran.
	eksOperations []any
	// adminRoleARN is the ARN of the admin role of the account, "" if the
	// account has none.
	adminRoleARN string
	// ensureEKSNetworkErr, ensureEKSRolesErr, createEKSClusterErr and
	// grantEKSAdminRoleErr fail the operations. A failed CreateEKSCluster
	// leaves the cluster creating.
	ensureEKSNetworkErr  error
	ensureEKSRolesErr    error
	createEKSClusterErr  error
	grantEKSAdminRoleErr error
	// beforeDeleteEKSCluster runs before an EKS cluster is deleted.
	beforeDeleteEKSCluster func()
}

// fakeEKSCluster is an EKS cluster with the parameters it was created with.
type fakeEKSCluster struct {
	params awsaccount.EKSClusterParams
	// active is false while the cluster is creating.
	active bool
}

// Operations of the fake EKS account. They hold the parameters of the calls.
type (
	ensuredEKSNetwork struct{ name, region string }
	ensuredEKSRoles   struct{ name string }
	createdEKSCluster struct{ params awsaccount.EKSClusterParams }
	grantedEKSAdmin   struct{ params awsaccount.EKSClusterParams }
	readEKSKubeconfig struct{ name, region string }
	deletedEKSCluster struct{ name, region string }
	deletedEKSRoles   struct{ name string }
	deletedEKSNetwork struct{ name, region string }
)

func (f *fakeEKS) EnsureEKSNetwork(_ context.Context, name, region string) (awsaccount.EKSNetwork, error) {
	f.eksOperations = append(f.eksOperations, ensuredEKSNetwork{name, region})
	if f.ensureEKSNetworkErr != nil {
		return awsaccount.EKSNetwork{}, f.ensureEKSNetworkErr
	}
	network := awsaccount.EKSNetwork{VPCID: "vpc-" + name}
	for _, suffix := range []string{"a", "b", "c"} {
		network.Subnets = append(network.Subnets, awsaccount.EKSSubnet{ID: "subnet-" + name + "-" + suffix, Zone: region + suffix})
	}
	f.networks[name] = network
	return network, nil
}

func (f *fakeEKS) EnsureEKSRoles(_ context.Context, name string) (awsaccount.EKSRoleARNs, error) {
	f.eksOperations = append(f.eksOperations, ensuredEKSRoles{name})
	if f.ensureEKSRolesErr != nil {
		return awsaccount.EKSRoleARNs{}, f.ensureEKSRolesErr
	}
	roles := awsaccount.EKSRoleARNs{
		Cluster: "arn:aws:iam::123456789012:role/" + name + "-eks-cluster",
		Node:    "arn:aws:iam::123456789012:role/" + name + "-eks-node",
	}
	f.roles[name] = roles
	return roles, nil
}

func (f *fakeEKS) CreateEKSCluster(_ context.Context, params awsaccount.EKSClusterParams) error {
	f.eksOperations = append(f.eksOperations, createdEKSCluster{params})
	if f.networks[params.Name].VPCID != params.Network.VPCID || f.roles[params.Name] != params.Roles {
		return fmt.Errorf("EKS cluster %s needs the network and roles that exist", params.Name)
	}
	if f.createEKSClusterErr != nil {
		f.clusters[params.Name] = fakeEKSCluster{params: params}
		return f.createEKSClusterErr
	}
	f.clusters[params.Name] = fakeEKSCluster{params: params, active: true}
	return nil
}

func (f *fakeEKS) GrantEKSAdminRole(_ context.Context, params awsaccount.EKSClusterParams) (string, error) {
	f.eksOperations = append(f.eksOperations, grantedEKSAdmin{params})
	if f.grantEKSAdminRoleErr != nil {
		return "", f.grantEKSAdminRoleErr
	}
	return f.adminRoleARN, nil
}

func (f *fakeEKS) EKSKubeconfig(_ context.Context, name, region string) ([]byte, error) {
	f.eksOperations = append(f.eksOperations, readEKSKubeconfig{name, region})
	if !f.clusters[name].active {
		return nil, fmt.Errorf("EKS cluster %s is not active", name)
	}
	return []byte(testEKSKubeconfig), nil
}

func (f *fakeEKS) DeleteEKSCluster(_ context.Context, name, region string) error {
	f.eksOperations = append(f.eksOperations, deletedEKSCluster{name, region})
	if f.beforeDeleteEKSCluster != nil {
		f.beforeDeleteEKSCluster()
	}
	delete(f.clusters, name)
	return nil
}

func (f *fakeEKS) DeleteEKSRoles(_ context.Context, name string) error {
	f.eksOperations = append(f.eksOperations, deletedEKSRoles{name})
	if _, found := f.clusters[name]; found {
		return errors.New("roles of EKS cluster " + name + " are in use")
	}
	delete(f.roles, name)
	return nil
}

func (f *fakeEKS) DeleteEKSNetwork(_ context.Context, name, region string) error {
	f.eksOperations = append(f.eksOperations, deletedEKSNetwork{name, region})
	if _, found := f.clusters[name]; found {
		return errors.New("network of EKS cluster " + name + " is in use")
	}
	delete(f.networks, name)
	return nil
}
