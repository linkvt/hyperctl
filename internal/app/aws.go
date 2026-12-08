package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/urfave/cli/v3"

	"github.com/linkvt/hyperctl/internal/awsaccount"
	"github.com/linkvt/hyperctl/internal/hypershift"
	"github.com/linkvt/hyperctl/internal/xdg"
)

// AWSAccount are the AWS account operations hyperctl uses.
type AWSAccount interface {
	// CallerIdentity returns the ARN of the credentials in use.
	CallerIdentity(ctx context.Context) (string, error)
	// SpotRoleExists reports whether the EC2 Spot service-linked role exists.
	SpotRoleExists(ctx context.Context) (bool, error)
	// BucketRegion returns the region of a bucket and whether it exists.
	BucketRegion(ctx context.Context, bucket string) (string, bool, error)
	// CreatePublicBucket creates a bucket with publicly readable objects.
	CreatePublicBucket(ctx context.Context, bucket, region string) error
	// BucketObjects returns the keys of the objects in a bucket in region.
	BucketObjects(ctx context.Context, bucket, region string) ([]string, error)
	// DeleteBucket deletes an empty bucket in region.
	DeleteBucket(ctx context.Context, bucket, region string) error
	// FirstZone returns the first available availability zone of a region.
	FirstZone(ctx context.Context, region string) (string, error)
	// Zones returns the first n available availability zones of a region.
	Zones(ctx context.Context, region string, n int) ([]string, error)
	// PublicZones returns the names of the public DNS zones.
	PublicZones(ctx context.Context) ([]string, error)
	// ClusterDNS describes the DNS entries of a cluster with the given name.
	ClusterDNS(ctx context.Context, baseDomain, name string) ([]string, error)
	// DeleteClusterDNS deletes the DNS entries of a cluster with the given name.
	DeleteClusterDNS(ctx context.Context, baseDomain, name string) error
	// EnsureDNSZone creates the public zone unless it exists and delegates it
	// from the zone of the base domain.
	EnsureDNSZone(ctx context.Context, baseDomain, zone string) error

	// EnsureEKSNetwork creates the VPC with subnets of an EKS cluster unless
	// it exists.
	EnsureEKSNetwork(ctx context.Context, name, region string) (awsaccount.EKSNetwork, error)
	// EnsureEKSRoles creates the IAM roles of an EKS cluster unless they
	// exist.
	EnsureEKSRoles(ctx context.Context, name string) (awsaccount.EKSRoleARNs, error)
	// CreateEKSCluster creates an EKS cluster with Auto Mode and waits until
	// it is active.
	CreateEKSCluster(ctx context.Context, params awsaccount.EKSClusterParams) error
	// GrantEKSAdminRole gives the role <account ID>-admin cluster admin
	// access to an EKS cluster, which the SAML login of the account uses,
	// e.g. in the EKS console. It returns the ARN of the role, or "" if the
	// account has no such role.
	GrantEKSAdminRole(ctx context.Context, params awsaccount.EKSClusterParams) (string, error)
	// EKSKubeconfig returns a kubeconfig that reaches an EKS cluster with
	// the credentials of the aws CLI.
	EKSKubeconfig(ctx context.Context, name, region string) ([]byte, error)
	// DeleteEKSCluster, DeleteEKSRoles and DeleteEKSNetwork delete what the
	// operations above created, and wait until the cluster is gone. Deleting
	// what does not exist is not an error. The cluster goes first, the roles
	// and the network can only be deleted after it.
	DeleteEKSCluster(ctx context.Context, name, region string) error
	DeleteEKSRoles(ctx context.Context, name string) error
	DeleteEKSNetwork(ctx context.Context, name, region string) error
}

// awsPlatform creates OpenShift and EKS management clusters on AWS, and AWS
// hosted clusters.
type awsPlatform struct {
	deps     Deps
	dirs     xdg.Dirs
	clusters clusterStore
}

// awsBase is what a create run on AWS needs whatever the distribution.
type awsBase struct {
	awsPlatform
	st    state
	cfg   config
	setup setup
	// yes deletes DNS leftovers without confirmation.
	yes        bool
	oidcBucket string
	// credentialsFile and oidcBucketRegion are found by checkAccount and
	// prepare.
	credentialsFile  string
	oidcBucketRegion string
}

// newCreate returns the create run of the distribution.
func (a awsPlatform) newCreate(cmd *cli.Command, st state, cfg config, setup setup, distribution string) (platformCreate, error) {
	if !setup.operator() && cmd.IsSet("oidc-bucket") {
		return nil, fmt.Errorf("--oidc-bucket does not apply to setup %s", setup)
	}
	base := awsBase{
		awsPlatform: a,
		st:          st,
		cfg:         cfg,
		setup:       setup,
		yes:         cmd.Bool("yes"),
		oidcBucket:  flagOr(cmd, "oidc-bucket", oidcBucket(cfg)),
	}
	if distribution == distributionEKS {
		return &awsEKSCreate{awsBase: base}, nil
	}
	return newAWSOpenShiftCreate(cmd, base)
}

func (b awsBase) defaultRegion() string {
	return cmp.Or(b.cfg.Region, b.st.LastRegions.AWS, b.deps.DefaultRegion)
}

func (b awsBase) defaultBaseDomain() string {
	return b.cfg.BaseDomain
}

func (b awsBase) baseDomains(ctx context.Context) ([]string, error) {
	zones, err := b.deps.AWS.PublicZones(ctx)
	if err != nil {
		return nil, err
	}
	return topLevelZones(zones), nil
}

func (b awsBase) rememberBaseDomain(cfg *config, baseDomain string) {
	cfg.BaseDomain = baseDomain
}

func (b awsBase) regionPrompt() (string, string) {
	return "AWS region", ""
}

func (b awsBase) rememberRegion(st *state, region string) {
	st.LastRegions.AWS = region
}

func (b awsBase) missingOIDCBucket() []string {
	if b.setup.operator() && b.oidcBucket == "" {
		return []string{"--oidc-bucket"}
	}
	return nil
}

func (b awsBase) summary() []string {
	if !b.setup.operator() {
		return nil
	}
	return []string{"OIDC bucket:    " + b.oidcBucket}
}

// checkAccount checks the AWS identity and, for the HyperShift operator, that
// the AWS credentials file it uses exists.
func (b *awsBase) checkAccount(ctx context.Context, p progress) error {
	var identity string
	err := p.wait(ctx, "Checking the AWS identity", func(ctx context.Context) error {
		var err error
		identity, err = requireIAMUser(ctx, b.deps.AWS)
		return err
	})
	if err != nil {
		return err
	}
	p.done("AWS identity %s", identity)
	if !b.setup.operator() {
		return nil
	}
	if b.credentialsFile, err = awsCredentialsFile(); err != nil {
		return err
	}
	p.done("AWS credentials file %s", b.credentialsFile)
	return nil
}

// prepare checks the AWS account prerequisites of the HyperShift operator and
// hosted clusters before anything is installed, so failures surface before
// the long-running installation, and deletes DNS leftovers of previous
// clusters with the same names.
func (b *awsBase) prepare(ctx context.Context, p progress, opts createOptions) error {
	p.step("Checking the AWS account")
	if b.setup.operator() {
		var err error
		if b.oidcBucketRegion, err = ensureAWSPrerequisites(ctx, p, b.deps.AWS, b.oidcBucket, opts.Region); err != nil {
			return err
		}
	}
	untracked, err := untrackedClusterNames(b.clusters, opts)
	if err != nil {
		return err
	}
	return deleteDNSLeftovers(ctx, p, b.deps, b.yes, opts.BaseDomain, untracked...)
}

// installOperatorWith installs the HyperShift operator with the parameters
// operatorParams returns, extended by the distribution.
func (b awsBase) installOperatorWith(ctx context.Context, p progress, hs Hypershift, params hypershift.InstallParams) error {
	start := time.Now()
	if err := hs.Install(ctx, params); err != nil {
		return err
	}
	p.done("Installed the HyperShift operator (%s)", since(start))
	return nil
}

// operatorParams are the parameters of installing the HyperShift operator
// that do not depend on the distribution: where it stores OIDC documents and
// which credentials it uses.
func (b awsBase) operatorParams(opts createOptions) hypershift.InstallParams {
	return hypershift.InstallParams{
		OIDCBucket:         b.oidcBucket,
		OIDCBucketRegion:   b.oidcBucketRegion,
		AWSCredentialsFile: b.credentialsFile,

		StandaloneKarpenterOperator: opts.StandaloneKarpenterOperator,
	}
}

// oidcBucket returns the OIDC bucket from the config file, by default
// derived from $USER, or "" if neither is set.
func oidcBucket(cfg config) string {
	if cfg.OIDCBucket != "" {
		return cfg.OIDCBucket
	}
	if user := os.Getenv("USER"); user != "" {
		return user + "-hypershift-oidc"
	}
	return ""
}

// requireIAMUser fails unless the AWS credentials belong to an IAM user.
// Cluster installation must not run with temporary SAML (assumed role)
// credentials, e.g. from within an rh-aws-saml-login shell.
func requireIAMUser(ctx context.Context, account AWSAccount) (string, error) {
	identity, err := account.CallerIdentity(ctx)
	if err != nil {
		return "", err
	}
	parsed, err := arn.Parse(identity)
	if err != nil {
		return "", fmt.Errorf("parsing AWS caller identity %q: %w", identity, err)
	}
	if strings.HasPrefix(parsed.Resource, "assumed-role/") {
		return "", fmt.Errorf("AWS credentials are an assumed role (%s), clusters must be created with IAM user credentials; leave any rh-aws-saml-login shell and unset AWS_* session variables", identity)
	}
	if !strings.HasPrefix(parsed.Resource, "user/") {
		return "", fmt.Errorf("AWS credentials %s are not an IAM user", identity)
	}
	return identity, nil
}

// awsCredentialsFile returns the AWS shared credentials file the HyperShift
// operator uses to write OIDC documents. The operator reads its default
// profile.
func awsCredentialsFile() (string, error) {
	path := os.Getenv("AWS_SHARED_CREDENTIALS_FILE")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, ".aws", "credentials")
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("AWS credentials file for the HyperShift operator: %w", err)
	}
	return path, nil
}

// ensureAWSPrerequisites checks that the EC2 Spot service-linked role
// exists. It creates the OIDC bucket in region if missing and returns the
// region of the bucket.
func ensureAWSPrerequisites(ctx context.Context, p progress, account AWSAccount, bucket, region string) (string, error) {
	var exists bool
	err := p.wait(ctx, "Checking the EC2 Spot service-linked role", func(ctx context.Context) error {
		var err error
		exists, err = account.SpotRoleExists(ctx)
		return err
	})
	if err != nil {
		return "", err
	}
	if !exists {
		return "", errors.New("the EC2 Spot service-linked role AWSServiceRoleForEC2Spot is missing in the AWS account, create it with: aws iam create-service-linked-role --aws-service-name spot.amazonaws.com")
	}
	p.done("EC2 Spot service-linked role exists")

	var bucketRegion string
	var found bool
	err = p.wait(ctx, "Checking OIDC bucket "+bucket, func(ctx context.Context) error {
		var err error
		bucketRegion, found, err = account.BucketRegion(ctx, bucket)
		return err
	})
	if err != nil {
		return "", err
	}
	if found {
		p.done("OIDC bucket %s exists in %s", bucket, bucketRegion)
		return bucketRegion, nil
	}
	err = p.wait(ctx, "Creating OIDC bucket "+bucket+" in "+region, func(ctx context.Context) error {
		return account.CreatePublicBucket(ctx, bucket, region)
	})
	if err != nil {
		return "", err
	}
	p.done("Created OIDC bucket %s in %s", bucket, region)
	return region, nil
}

// untrackedClusterNames returns the names of the clusters to create that
// hyperctl has no record of. DNS entries with these names are leftovers.
func untrackedClusterNames(clusters clusterStore, opts createOptions) ([]string, error) {
	candidates := map[string]clusterRef{opts.Name: managementCluster(opts.Name)}
	if opts.Setup.hosted() {
		candidates[opts.HostedName] = hostedCluster(opts.Name, opts.HostedName)
	}
	var names []string
	for name, c := range candidates {
		_, found, err := clusters.load(c)
		if err != nil {
			return nil, err
		}
		if !found {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func (a awsPlatform) destroyHosted(ctx context.Context, p progress, hs Hypershift, yes, force bool, mgmt, hosted string) error {
	return destroyHostedCluster(ctx, p, yes, force, a.deps, hs, a.clusters, mgmt, hosted)
}

func (a awsPlatform) destroyMgmt(ctx context.Context, p progress, yes bool, name string) error {
	record, _, err := a.clusters.load(managementCluster(name))
	if err != nil {
		return err
	}
	if record.distribution() == distributionEKS {
		return destroyEKSCluster(ctx, p, a.deps, a.clusters, name)
	}
	return destroyMgmtCluster(ctx, p, yes, a.deps, a.dirs, a.clusters, name)
}

// destroyShared deletes the OIDC bucket if it holds no documents. Documents
// may belong to hosted clusters that hyperctl doesn't know about, as the
// bucket may have been created before hyperctl. The EC2 Spot service-linked
// role is kept, other users of the account share it.
func (a awsPlatform) destroyShared(ctx context.Context, p progress, yes bool) error {
	p.done("Keeping the EC2 Spot service-linked role, the whole account shares it")
	cfg, err := loadConfig(a.dirs.Config)
	if err != nil {
		return err
	}
	bucket := oidcBucket(cfg)
	if bucket == "" {
		p.done("No OIDC bucket configured")
		return nil
	}
	var region string
	var found bool
	var objects []string
	err = p.wait(ctx, "Checking OIDC bucket "+bucket, func(ctx context.Context) error {
		var err error
		if region, found, err = a.deps.AWS.BucketRegion(ctx, bucket); err != nil || !found {
			return err
		}
		objects, err = a.deps.AWS.BucketObjects(ctx, bucket, region)
		return err
	})
	if err != nil {
		return err
	}
	if !found {
		p.done("OIDC bucket %s does not exist", bucket)
		return nil
	}
	if len(objects) > 0 {
		return fmt.Errorf("OIDC bucket %s holds the documents of hosted clusters with infra IDs %s; for each one that no longer exists, delete them with: aws s3 rm --recursive s3://%s/<infra ID>", bucket, strings.Join(topLevelPrefixes(objects), ", "), bucket)
	}
	if !yes {
		if !a.deps.Interactive {
			return errors.New("destroying the shared AWS resources requires confirmation, pass --yes")
		}
		if err := confirmDestroy(ctx, []string{"OIDC bucket " + bucket}); err != nil {
			return err
		}
	}
	err = p.wait(ctx, "Deleting OIDC bucket "+bucket, func(ctx context.Context) error {
		return a.deps.AWS.DeleteBucket(ctx, bucket, region)
	})
	if err != nil {
		return err
	}
	p.done("Deleted OIDC bucket %s", bucket)
	return nil
}

// topLevelPrefixes returns the distinct first path segments of object keys,
// sorted. HyperShift stores the documents of a hosted cluster below its infra
// ID.
func topLevelPrefixes(keys []string) []string {
	var prefixes []string
	for _, key := range keys {
		prefix, _, _ := strings.Cut(key, "/")
		if !slices.Contains(prefixes, prefix) {
			prefixes = append(prefixes, prefix)
		}
	}
	slices.Sort(prefixes)
	return prefixes
}
