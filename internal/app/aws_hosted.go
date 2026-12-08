package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/linkvt/hyperctl/internal/hypershift"
	"github.com/linkvt/hyperctl/internal/ocp"
)

// hostedClusterZones is the number of availability zones of a hosted cluster,
// so that Karpenter can fall back to another zone without capacity.
const hostedClusterZones = 2

// ensureHostedCluster creates the hosted cluster with AutoNode and writes its
// kubeconfig, unless it is already created. A hosted cluster on managed
// Kubernetes has the External DNS zone externalDNSDomain, which OpenShift
// management clusters do not use.
func ensureHostedCluster(ctx context.Context, p progress, hs Hypershift, aws AWSAccount, clusters clusterStore, opts createOptions, externalDNSDomain string) error {
	c := hostedCluster(opts.Name, opts.HostedName)
	installed, err := clusters.check(c)
	if err != nil {
		return err
	}
	if installed {
		p.done("Hosted cluster %s is already created", opts.HostedName)
		return nil
	}

	// The zones are chosen before recording the cluster, so that a failed
	// lookup does not leave an incomplete cluster behind.
	var zones []string
	err = p.wait(ctx, "Choosing availability zones", func(ctx context.Context) error {
		var err error
		zones, err = aws.Zones(ctx, opts.Region, hostedClusterZones)
		return err
	})
	if err != nil {
		return err
	}
	p.done("Hosted cluster in availability zones %s", strings.Join(zones, ", "))

	// The infra ID is chosen and recorded before creating the cluster, so
	// that its AWS resources can be destroyed without the management
	// cluster, even if creating did not complete.
	infraID := hypershift.NewInfraID(opts.HostedName)
	if err := clusters.begin(c, clusterRecord{
		Platform:   platformAWS,
		Release:    opts.Release,
		Region:     opts.Region,
		BaseDomain: opts.BaseDomain,
		InfraID:    infraID,
	}); err != nil {
		return err
	}
	p.info("Creating with AutoNode and waiting until it is available")
	start := time.Now()
	params := hypershift.CreateClusterParams{
		Name:         opts.HostedName,
		InfraID:      infraID,
		Region:       opts.Region,
		Zones:        zones,
		BaseDomain:   opts.BaseDomain,
		PullSecret:   opts.PullSecret,
		ReleaseImage: ocp.ParseRelease(opts.Release).PullSpec,
		SSHKey:       opts.SSHKey,
	}
	if externalDNSDomain != "" {
		params.ExternalDNSDomain = externalDNSDomain
		params.Annotations = []string{podSecurityOverride}
	}
	if err := hs.CreateCluster(ctx, params); err != nil {
		return err
	}
	p.done("Created hosted cluster %s (%s)", opts.HostedName, since(start))

	kubeconfig, err := hs.HostedKubeconfig(ctx, opts.HostedName)
	if err != nil {
		return err
	}
	kubeconfigPath := clusters.kubeconfig(c)
	if err := writeFile(kubeconfigPath, kubeconfig); err != nil {
		return err
	}
	p.done("Wrote kubeconfig %s", kubeconfigPath)
	return clusters.markInstalled(c)
}

// destroyHostedCluster destroys an AWS hosted cluster with hypershift, only
// its AWS resources if the management cluster is unreachable.
func destroyHostedCluster(ctx context.Context, p progress, yes, force bool, deps Deps, hs Hypershift, clusters clusterStore, mgmt, hosted string) error {
	c := hostedCluster(mgmt, hosted)
	record, found, err := clusters.destroying(c)
	if err != nil {
		return err
	}
	if !found {
		p.done("Creation never started, nothing to destroy")
		return nil
	}
	params := hypershift.DestroyClusterParams{
		Name:       hosted,
		InfraID:    record.InfraID,
		Region:     record.Region,
		BaseDomain: record.BaseDomain,
		Force:      force,
	}
	var ready bool
	_ = p.wait(ctx, "Checking the management cluster API", func(ctx context.Context) error {
		ready = deps.Cluster.Ready(ctx, clusters.kubeconfig(managementCluster(mgmt)))
		return nil
	})
	start := time.Now()
	switch {
	case ready:
		p.info("Destroying")
		if err := hs.DestroyCluster(ctx, params); err != nil {
			return err
		}
	case record.InfraID != "":
		p.info("Management cluster unreachable, destroying the AWS resources of infra ID %s", record.InfraID)
		if err := hs.DestroyInfra(ctx, params); err != nil {
			return err
		}
	default:
		return fmt.Errorf("management cluster unreachable and the infra ID of hosted cluster %s is unknown, destroy its AWS resources manually", hosted)
	}
	p.done("Destroyed hosted cluster %s (%s)", hosted, since(start))
	if err := deleteDNSLeftovers(ctx, p, deps, yes, record.BaseDomain, hosted); err != nil {
		return err
	}
	return clusters.forget(c)
}
