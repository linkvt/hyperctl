package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/linkvt/hyperctl/internal/azureaccount"
	"github.com/linkvt/hyperctl/internal/hypershift"
	"github.com/linkvt/hyperctl/internal/xdg"
)

const defaultAzureLocation = "westus3"

// AzureAccount are the Azure operations hyperctl uses, with the credentials
// of the Azure CLI login. Deleting a missing resource is not an error.
type AzureAccount interface {
	// Subscription returns the default subscription of the Azure CLI login.
	Subscription(ctx context.Context) (azureaccount.Subscription, error)
	// AvailableZones returns the zones of a location that offer a VM size
	// without restrictions. It fails if the location does not offer it.
	AvailableZones(ctx context.Context, location, vmSize string) ([]string, error)

	// EnsureResourceGroup creates a resource group unless it exists and
	// reports whether it was created.
	EnsureResourceGroup(ctx context.Context, name, location string) (bool, error)
	// DeleteResourceGroups deletes resource groups and waits until they are
	// gone.
	DeleteResourceGroups(ctx context.Context, names ...string) error

	// CreateServicePrincipal returns the service principal of the
	// application with the display name, creating both if missing, and adds
	// a new client secret to the application.
	CreateServicePrincipal(ctx context.Context, displayName string) (azureaccount.ServicePrincipal, error)
	// ServicePrincipalObjectID returns the object ID of the service principal
	// of an application and whether it exists.
	ServicePrincipalObjectID(ctx context.Context, appID string) (string, bool, error)
	// DeleteApplication deletes an application and its service principal.
	DeleteApplication(ctx context.Context, appID string) error
	// EnsureRoleAssignment assigns a built-in role, given by its role
	// definition ID, to a service principal at a scope unless it is assigned.
	EnsureRoleAssignment(ctx context.Context, scope, roleDefinitionID, principalID string) error
	// DeleteRoleAssignments deletes the role assignments of a principal at
	// exactly the scope.
	DeleteRoleAssignments(ctx context.Context, scope, principalID string) error
	// IdentityPrincipalID returns the principal ID of a user-assigned managed
	// identity and whether it exists.
	IdentityPrincipalID(ctx context.Context, resourceGroup, name string) (string, bool, error)

	// EnsureOIDCIssuer creates a storage account with a publicly readable
	// container of the same name unless they exist, and uploads the
	// documents, keyed by their path in the container.
	EnsureOIDCIssuer(ctx context.Context, resourceGroup, storageAccount, location string, documents map[string][]byte) error

	// DNSZones lists the public DNS zones of the subscription.
	DNSZones(ctx context.Context) ([]azureaccount.DNSZone, error)
	// EnsureDNSZone creates a public DNS zone unless it exists and returns
	// its name servers.
	EnsureDNSZone(ctx context.Context, resourceGroup, zone string) ([]string, error)
	// EnsureNSRecord sets the name servers of an NS record set.
	EnsureNSRecord(ctx context.Context, resourceGroup, zone, name string, nameServers []string) error
	// DNSRecords lists the record sets of a zone.
	DNSRecords(ctx context.Context, resourceGroup, zone string) ([]azureaccount.DNSRecord, error)
	// DeleteDNSRecord deletes a record set.
	DeleteDNSRecord(ctx context.Context, resourceGroup, zone string, record azureaccount.DNSRecord) error

	// CreateAKSCluster creates an AKS cluster and waits until it is
	// provisioned.
	CreateAKSCluster(ctx context.Context, params azureaccount.AKSClusterParams) error
	// AKSAdminKubeconfig returns the admin kubeconfig of an AKS cluster.
	AKSAdminKubeconfig(ctx context.Context, resourceGroup, name string) ([]byte, error)
}

// azurePlatform creates AKS management clusters and Azure hosted clusters,
// together with the Azure resources they share with later clusters.
type azurePlatform struct {
	deps     Deps
	dirs     xdg.Dirs
	clusters clusterStore
}

// azureCreate is a create run on Azure.
type azureCreate struct {
	azurePlatform
	st    state
	cfg   config
	setup setup
	size  aksSize
	// subscription, zones, dnsZones and shared are found by checkAccount,
	// baseDomains and prepare.
	subscription azureaccount.Subscription
	zones        []string
	dnsZones     []azureaccount.DNSZone
	shared       azureShared
}

func (a azurePlatform) newCreate(cmd *cli.Command, st state, cfg config, setup setup, _ string) (platformCreate, error) {
	if cmd.IsSet("oidc-bucket") {
		return nil, errors.New("--oidc-bucket does not apply to azure, it uses the OIDC issuer of the shared Azure resources")
	}
	if !setup.operator() {
		// AKS needs no release, pull secret or base domain.
		for _, name := range []string{"release", "base-domain", "pull-secret"} {
			if cmd.IsSet(name) {
				return nil, fmt.Errorf("--%s does not apply to setup %s on azure", name, setup)
			}
		}
	}
	if setup.operator() && !cmd.Bool("standalone-karpenter-operator") {
		return nil, errors.New("AutoNode on Azure requires the standalone karpenter-operator, remove --standalone-karpenter-operator=false")
	}
	run := &azureCreate{
		azurePlatform: a,
		st:            st,
		cfg:           cfg,
		setup:         setup,
		size: aksSize{
			VMSize: flagOr(cmd, "instance-type", cmp.Or(cfg.Azure.MgmtVMSize, defaultAzureVMSize)),
			Nodes:  cmp.Or(cfg.Azure.MgmtNodes, defaultAKSNodes),
		},
	}
	if cmd.IsSet("workers") {
		run.size.Nodes = cmd.Int("workers")
	}
	return run, nil
}

func (r *azureCreate) defaultRegion() string {
	return cmp.Or(r.cfg.Azure.Location, r.st.LastRegions.Azure, defaultAzureLocation)
}

func (r *azureCreate) defaultBaseDomain() string {
	return r.cfg.Azure.BaseDomain
}

func (r *azureCreate) baseDomains(ctx context.Context) ([]string, error) {
	zones, err := r.listDNSZones(ctx)
	if err != nil {
		return nil, err
	}
	return topLevelZones(dnsZoneNames(zones)), nil
}

// rememberBaseDomain saves the base domain. Its resource group is found from
// the zones when needed, a saved one would be taken for an override.
func (r *azureCreate) rememberBaseDomain(cfg *config, baseDomain string) {
	cfg.Azure.BaseDomain = baseDomain
}

// baseDomainGroup returns the resource group of the base domain's DNS zone,
// from the config file or else the zones of the subscription.
func (r *azureCreate) baseDomainGroup(ctx context.Context, baseDomain string) (string, error) {
	if r.cfg.Azure.BaseDomainResourceGroup != "" {
		return r.cfg.Azure.BaseDomainResourceGroup, nil
	}
	zones, err := r.listDNSZones(ctx)
	if err != nil {
		return "", err
	}
	group, err := pickZoneGroup(baseDomain, dnsZoneGroups(zones, baseDomain), "")
	if err != nil {
		return "", err
	}
	if group == "" {
		return "", fmt.Errorf("no public DNS zone %s in the subscription, set azure.baseDomainResourceGroup in the config file for a zone that is not listed", baseDomain)
	}
	return group, nil
}

// listDNSZones lists the public DNS zones of the subscription once.
func (r *azureCreate) listDNSZones(ctx context.Context) ([]azureaccount.DNSZone, error) {
	if r.dnsZones == nil {
		var err error
		if r.dnsZones, err = r.deps.Azure.DNSZones(ctx); err != nil {
			return nil, err
		}
	}
	return r.dnsZones, nil
}

// needsRelease reports whether the HyperShift operator is installed, AKS
// needs no release, the operator needs the pull secret and the shared
// resources the base domain.
func (r *azureCreate) needsRelease() bool {
	return r.setup.operator()
}

func (r *azureCreate) regionPrompt() (string, string) {
	return "Azure location", "e.g. " + defaultAzureLocation + ", germanywestcentral, eastus"
}

func (r *azureCreate) promptSize(ctx context.Context, cmd *cli.Command) error {
	if cmd.IsSet("instance-type") || cmd.IsSet("workers") {
		return nil
	}
	return promptAKSSize(ctx, r.setup.clusterTitle()+" size", &r.size)
}

func (r *azureCreate) missing() []string {
	if r.size.VMSize == "" {
		return []string{"--instance-type"}
	}
	return nil
}

func (r *azureCreate) describeSize() string {
	return r.size.describe()
}

func (r *azureCreate) summary() []string {
	return nil
}

func (r *azureCreate) rememberRegion(st *state, region string) {
	st.LastRegions.Azure = region
}

func (r *azureCreate) checkAccount(ctx context.Context, p progress) error {
	err := p.wait(ctx, "Checking the Azure login", func(ctx context.Context) error {
		var err error
		r.subscription, err = r.deps.Azure.Subscription(ctx)
		return err
	})
	if err != nil {
		return err
	}
	p.done("Azure subscription %s (%s)", r.subscription.Name, r.subscription.ID)
	return nil
}

// prepare checks that the location offers the VM size of the AKS nodes and,
// for the HyperShift operator, creates the shared Azure resources that are
// missing.
func (r *azureCreate) prepare(ctx context.Context, p progress, opts createOptions) error {
	p.step("Checking the Azure subscription")
	var zones []string
	err := p.wait(ctx, "Checking "+r.size.VMSize+" in "+opts.Region, func(ctx context.Context) error {
		var err error
		zones, err = r.deps.Azure.AvailableZones(ctx, opts.Region, r.size.VMSize)
		return err
	})
	if err != nil {
		return err
	}
	r.zones = zones[:min(len(zones), aksZones)]
	p.done("%s is available in %s (zones: %s)", r.size.VMSize, opts.Region, strings.Join(r.zones, ", "))
	if !r.setup.operator() {
		return nil
	}

	p.step("Shared Azure resources")
	var baseDomainGroup string
	err = p.wait(ctx, "Looking for the DNS zone of "+opts.BaseDomain, func(ctx context.Context) error {
		var err error
		baseDomainGroup, err = r.baseDomainGroup(ctx, opts.BaseDomain)
		return err
	})
	if err != nil {
		return err
	}
	if r.shared, err = newAzureShared(r.dirs, r.cfg, r.subscription, opts.BaseDomain, baseDomainGroup, opts.Region); err != nil {
		return err
	}
	return ensureAzureShared(ctx, p, r.deps.Azure, r.shared)
}

func (r *azureCreate) createMgmt(ctx context.Context, p progress, opts createOptions) error {
	return ensureAKSCluster(ctx, p, r.deps.Azure, r.clusters, opts, r.size, r.zones)
}

func (r *azureCreate) installOperator(ctx context.Context, p progress, hs Hypershift, opts createOptions) error {
	kubeconfig := r.clusters.kubeconfig(managementCluster(opts.Name))
	return installAzureOperator(ctx, p, r.deps.Cluster, hs, kubeconfig, opts, r.shared)
}

// installAzureOperator installs the HyperShift operator with External DNS,
// after adding the CRDs it expects from an OpenShift cluster.
func installAzureOperator(ctx context.Context, p progress, cluster ClusterAPI, hs Hypershift, kubeconfig string, opts createOptions, shared azureShared) error {
	if err := applyHypershiftCRDs(ctx, p, cluster, kubeconfig); err != nil {
		return err
	}

	start := time.Now()
	if err := hs.InstallAzure(ctx, hypershift.InstallAzureParams{
		PullSecret:                 opts.PullSecret,
		ExternalDNSCredentialsFile: shared.ExternalDNSCredentialsFile,
		ExternalDNSDomain:          shared.DNSZone,
	}); err != nil {
		return err
	}
	p.done("Installed the HyperShift operator (%s)", since(start))
	return nil
}

func (r *azureCreate) createHosted(ctx context.Context, p progress, hs Hypershift, opts createOptions) error {
	return ensureAzureHostedCluster(ctx, p, r.deps.Azure, hs, r.clusters, opts, r.shared)
}

func (a azurePlatform) destroyHosted(ctx context.Context, p progress, hs Hypershift, _, force bool, mgmt, hosted string) error {
	return destroyAzureHostedCluster(ctx, p, force, a.deps, a.dirs, a.clusters, hs, mgmt, hosted)
}

func (a azurePlatform) destroyMgmt(ctx context.Context, p progress, _ bool, name string) error {
	return destroyAKSCluster(ctx, p, a.deps.Azure, a.clusters, name)
}

// destroyShared destroys the service principals, the delegation of the
// External DNS zone and the shared resource group.
func (a azurePlatform) destroyShared(ctx context.Context, p progress, yes bool) error {
	cfg, err := loadConfig(a.dirs.Config)
	if err != nil {
		return err
	}
	var subscription azureaccount.Subscription
	err = p.wait(ctx, "Checking the Azure login", func(ctx context.Context) error {
		var err error
		subscription, err = a.deps.Azure.Subscription(ctx)
		return err
	})
	if err != nil {
		return err
	}
	shared, err := newAzureShared(a.dirs, cfg, subscription, cfg.Azure.BaseDomain, cfg.Azure.BaseDomainResourceGroup, cfg.Azure.Location)
	if err != nil {
		return err
	}
	err = p.wait(ctx, "Looking for the base domain zone of the shared resources", func(ctx context.Context) error {
		return a.findBaseDomainZone(ctx, &shared)
	})
	if err != nil {
		return err
	}
	if shared.BaseDomain == "" {
		reason := "no base domain zone found"
		if cfg.Azure.BaseDomain != "" {
			reason = "no public DNS zone " + cfg.Azure.BaseDomain + " in the subscription"
		}
		p.warn("Not deleting the delegation of the External DNS zone: %s. If its NS record remains in the base domain zone, delete it by hand, or set azure.baseDomain and run destroy shared again.", reason)
	}
	if !yes {
		if !a.deps.Interactive {
			return errors.New("destroying the shared Azure resources requires confirmation, pass --yes")
		}
		items := []string{"service principals " + shared.ServicePrincipal + " and " + shared.ExternalDNSServicePrincipal}
		if shared.BaseDomain != "" {
			items = append(items, "NS record "+shared.delegationRecord()+" in "+shared.BaseDomain)
		}
		items = append(items, "resource group "+shared.ResourceGroup+" with the OIDC issuer and DNS zone "+shared.DNSZone)
		if err := confirmDestroy(ctx, items); err != nil {
			return err
		}
	}
	p.step("Shared Azure resources in subscription %s", subscription.Name)
	return destroyAzureShared(ctx, p, a.deps.Azure, a.dirs, shared)
}

// findBaseDomainZone completes the base domain and its resource group from the
// zones of the subscription. Without a configured base domain it is the zone
// the External DNS zone is delegated from. The resource group is the
// configured one if it holds the zone, else the one that does. Without such a
// zone it leaves the base domain empty, as nothing is delegated.
func (a azurePlatform) findBaseDomainZone(ctx context.Context, s *azureShared) error {
	if s.BaseDomain != "" && s.BaseDomainResourceGroup != "" {
		return nil
	}
	zones, err := a.deps.Azure.DNSZones(ctx)
	if err != nil {
		return err
	}
	if s.BaseDomain == "" {
		if s.DNSZone == "" {
			candidates := externalDNSZones(zones, s.ResourceGroup)
			if len(candidates) > 1 {
				return fmt.Errorf("resource group %s has several DNS zones below other zones: %s, set azure.dnsZone to the one to delete the delegation of, the delegations of the others stay", s.ResourceGroup, strings.Join(candidates, ", "))
			}
			if len(candidates) == 1 {
				s.DNSZone = candidates[0]
			}
		}
		s.BaseDomain, _ = parentZone(dnsZoneNames(zones), s.DNSZone)
	}
	s.BaseDomainResourceGroup, err = pickZoneGroup(s.BaseDomain, dnsZoneGroups(zones, s.BaseDomain), s.BaseDomainResourceGroup)
	if err != nil {
		return err
	}
	if s.BaseDomainResourceGroup == "" {
		s.BaseDomain = ""
	}
	return nil
}
