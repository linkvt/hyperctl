package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/linkvt/hyperctl/internal/awsaccount"
)

// gp3StorageClass is the default StorageClass of an EKS cluster. It is named
// like the StorageClass hypershift uses for the etcd volumes of hosted
// clusters on AWS.
const gp3StorageClass = `apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: gp3-csi
  annotations:
    storageclass.kubernetes.io/is-default-class: "true"
provisioner: ebs.csi.eks.amazonaws.com
volumeBindingMode: WaitForFirstConsumer
reclaimPolicy: Delete
allowVolumeExpansion: true
parameters:
  type: gp3
  encrypted: "true"
`

// maxDNSNameLength is the length limit of a DNS name, without the trailing
// dot.
const maxDNSNameLength = 253

// awsEKSCreate is a create run of an EKS cluster with Auto Mode on AWS, which
// sizes its nodes itself.
type awsEKSCreate struct {
	awsBase
}

// needsRelease reports whether the HyperShift operator is installed, EKS
// needs no release, the operator needs the pull secret and the base domain.
func (r *awsEKSCreate) needsRelease() bool {
	return r.setup.operator()
}

func (r *awsEKSCreate) promptSize(context.Context, *cli.Command) error {
	return nil
}

func (r *awsEKSCreate) missing() []string {
	return r.missingOIDCBucket()
}

func (r *awsEKSCreate) describeSize() string {
	return "EKS Auto Mode"
}

// checkAccount checks the AWS identity, the credentials file of the HyperShift
// operator and that the aws CLI is installed, as the kubeconfig of an EKS
// cluster runs it to get a token.
func (r *awsEKSCreate) checkAccount(ctx context.Context, p progress) error {
	if err := r.awsBase.checkAccount(ctx, p); err != nil {
		return err
	}
	path, err := r.deps.LookPath("aws")
	if err != nil {
		return fmt.Errorf("aws not found in PATH, the kubeconfig of EKS clusters needs the aws CLI: %w", err)
	}
	p.done("aws %s", path)
	return nil
}

// prepare checks the AWS account prerequisites of the HyperShift operator and
// deletes DNS leftovers of previous clusters with the same names, a cluster
// without the operator has no base domain. It fails before any EKS or
// Route 53 operation if the External DNS zone name is too long for DNS.
func (r *awsEKSCreate) prepare(ctx context.Context, p progress, opts createOptions) error {
	if !r.setup.operator() {
		return nil
	}
	if zone := strings.TrimSuffix(externalDNSZone(opts), "."); len(zone) > maxDNSNameLength {
		return fmt.Errorf("the External DNS zone %s has %d characters, DNS names have at most %d", zone, len(zone), maxDNSNameLength)
	}
	return r.awsBase.prepare(ctx, p, opts)
}

func (r *awsEKSCreate) createMgmt(ctx context.Context, p progress, opts createOptions) error {
	return ensureEKSCluster(ctx, p, r.deps, r.clusters, opts)
}

// installOperator creates the External DNS zone of the management cluster,
// then installs the HyperShift operator with External DNS for it, after
// adding the CRDs it expects from an OpenShift cluster. The zone name and
// the TXT owner ID are the same on every run, so that installing again
// leaves the DNS records of the hosted clusters alone.
func (r *awsEKSCreate) installOperator(ctx context.Context, p progress, hs Hypershift, opts createOptions) error {
	c := managementCluster(opts.Name)
	// The record must name the base domain before the zone exists, for
	// destroying the cluster to delete it.
	if err := r.clusters.recordBaseDomain(c, opts.BaseDomain); err != nil {
		return err
	}
	zone := externalDNSZone(opts)
	err := p.wait(ctx, "Creating the External DNS zone "+zone, func(ctx context.Context) error {
		return r.deps.AWS.EnsureDNSZone(ctx, opts.BaseDomain, zone)
	})
	if err != nil {
		return err
	}
	p.done("External DNS zone %s is delegated from %s", zone, opts.BaseDomain)
	if err := applyHypershiftCRDs(ctx, p, r.deps.Cluster, r.clusters.kubeconfig(c)); err != nil {
		return err
	}

	params := r.operatorParams(opts)
	params.PullSecret = opts.PullSecret
	params.ExternalDNSDomainFilter = zone
	params.ExternalDNSTXTOwnerID = opts.Name
	return r.installOperatorWith(ctx, p, hs, params)
}

func (r *awsEKSCreate) createHosted(ctx context.Context, p progress, hs Hypershift, opts createOptions) error {
	return ensureHostedCluster(ctx, p, hs, r.deps.AWS, r.clusters, opts, externalDNSZone(opts))
}

// externalDNSZone is the public zone for the DNS records of the hosted
// clusters of an EKS management cluster.
func externalDNSZone(opts createOptions) string {
	return opts.Name + "." + opts.BaseDomain
}

// ensureEKSCluster creates the EKS cluster unless it is installed, tracking
// progress in the cluster record. The record is saved before the first AWS
// resource is created, so that an interrupted creation can be destroyed.
func ensureEKSCluster(ctx context.Context, p progress, deps Deps, clusters clusterStore, opts createOptions) error {
	c := managementCluster(opts.Name)
	installed, err := clusters.check(c)
	if err != nil {
		return err
	}
	if installed {
		p.done("%s %s is already installed", opts.Setup.clusterTitle(), opts.Name)
		return nil
	}

	if err := clusters.begin(c, clusterRecord{
		Platform:     platformAWS,
		Distribution: distributionEKS,
		Region:       opts.Region,
		Release:      opts.Release,
	}); err != nil {
		return err
	}
	start := time.Now()
	var network awsaccount.EKSNetwork
	err = p.wait(ctx, "Creating the VPC", func(ctx context.Context) error {
		var err error
		network, err = deps.AWS.EnsureEKSNetwork(ctx, opts.Name, opts.Region)
		return err
	})
	if err != nil {
		return err
	}
	var zones []string
	for _, subnet := range network.Subnets {
		zones = append(zones, subnet.Zone)
	}
	p.done("Created VPC %s with subnets in %s", network.VPCID, strings.Join(zones, ", "))

	var roles awsaccount.EKSRoleARNs
	err = p.wait(ctx, "Creating the IAM roles", func(ctx context.Context) error {
		var err error
		roles, err = deps.AWS.EnsureEKSRoles(ctx, opts.Name)
		return err
	})
	if err != nil {
		return err
	}
	p.done("Created IAM roles %s and %s", roles.Cluster, roles.Node)

	params := awsaccount.EKSClusterParams{
		Name:    opts.Name,
		Region:  opts.Region,
		Roles:   roles,
		Network: network,
	}
	err = p.wait(ctx, "Creating EKS cluster "+opts.Name+" in "+opts.Region+", this takes about 10 minutes", func(ctx context.Context) error {
		return deps.AWS.CreateEKSCluster(ctx, params)
	})
	if err != nil {
		return err
	}
	p.done("Created EKS cluster %s", opts.Name)

	adminRole, err := deps.AWS.GrantEKSAdminRole(ctx, params)
	if err != nil {
		return err
	}
	if adminRole != "" {
		p.done("Granted cluster access to role %s", adminRole)
	}

	kubeconfig, err := deps.AWS.EKSKubeconfig(ctx, opts.Name, opts.Region)
	if err != nil {
		return err
	}
	if err := writeFile(clusters.kubeconfig(c), kubeconfig); err != nil {
		return err
	}
	storageClassPath := filepath.Join(clusters.dir(c), "storageclass.yaml")
	if err := os.WriteFile(storageClassPath, []byte(gp3StorageClass), 0o644); err != nil {
		return err
	}
	err = p.wait(ctx, "Creating the default StorageClass gp3-csi", func(ctx context.Context) error {
		return deps.Cluster.ApplyServerSide(ctx, clusters.kubeconfig(c), storageClassPath)
	})
	if err != nil {
		return err
	}
	p.done("Created the default StorageClass gp3-csi")
	if err := clusters.markInstalled(c); err != nil {
		return err
	}
	p.done("Installed %s %s (%s)", opts.Setup.clusterNoun(), opts.Name, since(start))
	return nil
}

// destroyEKSCluster deletes the EKS cluster, its roles and its network, and
// the External DNS zone if it had a base domain. Each step skips what does
// not exist, so it also destroys a cluster whose creation stopped at any
// point.
func destroyEKSCluster(ctx context.Context, p progress, deps Deps, clusters clusterStore, name string) error {
	c := managementCluster(name)
	record, found, err := clusters.destroying(c)
	if err != nil {
		return err
	}
	if !found {
		p.done("Creation never started, nothing to destroy")
		return nil
	}
	start := time.Now()
	err = p.wait(ctx, "Deleting EKS cluster "+name, func(ctx context.Context) error {
		return deps.AWS.DeleteEKSCluster(ctx, name, record.Region)
	})
	if err != nil {
		return err
	}
	err = p.wait(ctx, "Deleting the IAM roles", func(ctx context.Context) error {
		return deps.AWS.DeleteEKSRoles(ctx, name)
	})
	if err != nil {
		return err
	}
	err = p.wait(ctx, "Deleting the VPC", func(ctx context.Context) error {
		return deps.AWS.DeleteEKSNetwork(ctx, name, record.Region)
	})
	if err != nil {
		return err
	}
	if record.BaseDomain != "" {
		// hyperctl created the zone for this cluster, so it asks no confirmation.
		if err := deleteDNSLeftovers(ctx, p, deps, true, record.BaseDomain, name); err != nil {
			return err
		}
	}
	p.done("Destroyed management cluster %s (%s)", name, since(start))
	return clusters.forget(c)
}
