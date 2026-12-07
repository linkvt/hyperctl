package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/huh/v2"
	"github.com/urfave/cli/v3"
)

// errClusterAndName rejects --cluster together with --name, as one adds to
// an existing cluster and the other creates a new one.
var errClusterAndName = errors.New("--cluster adds to an existing cluster, --name names a new one, set only one")

// maxClusterNameLength keeps the longest IAM role name of an EKS cluster,
// <name>-eks-cluster, within the 64 characters IAM allows.
const maxClusterNameLength = 52

// validClusterName matches the characters cluster names allow.
var validClusterName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// createTarget are the clusters a create run creates. A new run creates a
// standalone or management cluster and, for setup hosted, a hosted cluster.
// A run that adds to an existing cluster installs the HyperShift operator
// on it and, for setup hosted, creates a hosted cluster.
type createTarget struct {
	platform     string
	distribution string
	name         string
	hostedName   string
	setup        setup
	// add marks a run that adds to the existing cluster mgmt.
	add  bool
	mgmt storedCluster
}

// resolveCreateTarget decides whether the run creates a new cluster or adds
// to an existing one, and resolves the platform, setup and names for it.
func resolveCreateTarget(ctx context.Context, p progress, cmd *cli.Command, deps Deps, clusters clusterList, st state) (createTarget, error) {
	if cmd.IsSet("cluster") && cmd.IsSet("name") {
		return createTarget{}, errClusterAndName
	}
	if _, err := matchingPlatformDistributions(cmd); err != nil {
		return createTarget{}, err
	}
	// A run that learns the distribution from a record or a prompt checks the
	// node size flags later.
	if cmd.IsSet("distribution") {
		if err := checkNodeSizeFlags(cmd, cmd.String("distribution")); err != nil {
			return createTarget{}, err
		}
	}
	mgmt, add, err := resolveCreateMode(ctx, cmd, deps, clusters, st)
	if err != nil {
		return createTarget{}, err
	}
	if add {
		return resolveAddTarget(ctx, p, cmd, deps, clusters, mgmt)
	}
	return resolveNewTarget(ctx, cmd, deps, clusters, st)
}

// resolveCreateMode returns the management cluster to add to and true, or
// false to create a new cluster. --cluster adds to the named cluster,
// --name creates a new one. Otherwise the run adds to the current cluster
// if its management cluster is installed, which a prompt may change to a
// new cluster.
func resolveCreateMode(ctx context.Context, cmd *cli.Command, deps Deps, clusters clusterList, st state) (storedCluster, bool, error) {
	if cmd.IsSet("cluster") {
		name := cmd.String("cluster")
		if name == "" {
			return storedCluster{}, false, errors.New("--cluster must not be empty")
		}
		c, found := clusters.find(name)
		if !found {
			return storedCluster{}, false, unknownClusterError(name, clusters)
		}
		mgmt, _ := clusters.find(c.mgmt)
		if !mgmt.installed() {
			return storedCluster{}, false, incompleteError(mgmt.clusterRef, mgmt.record.Phase)
		}
		return mgmt, true, nil
	}
	if cmd.IsSet("name") {
		return storedCluster{}, false, nil
	}
	current, found := clusters.find(st.Current)
	if !found {
		return storedCluster{}, false, nil
	}
	mgmt, _ := clusters.find(current.mgmt)
	if !mgmt.installed() {
		return storedCluster{}, false, nil
	}
	if !prompts(cmd, deps) {
		return mgmt, true, nil
	}
	add := true
	err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[bool]().
			Title("Create").
			Options(
				huh.NewOption("Add to "+mgmt.clusterRef.String(), true),
				huh.NewOption("New cluster", false),
			).
			Value(&add),
	)).RunWithContext(ctx)
	return mgmt, add, err
}

// resolveAddTarget takes the platform and distribution from the record of
// the existing cluster and resolves what to add to it.
func resolveAddTarget(ctx context.Context, p progress, cmd *cli.Command, deps Deps, clusters clusterList, mgmt storedCluster) (createTarget, error) {
	platform, distribution := mgmt.record.platform(), mgmt.record.distribution()
	if cmd.IsSet("platform") && cmd.String("platform") != platform {
		return createTarget{}, fmt.Errorf("%s runs on %s, create a cluster on %s with %s and --name", mgmt.clusterRef, platform, cmd.String("platform"), platformFlags(cmd.String("platform")))
	}
	if cmd.IsSet("distribution") && cmd.String("distribution") != distribution {
		return createTarget{}, fmt.Errorf("%s runs %s, create a cluster with %s and --name", mgmt.clusterRef, distribution, newClusterFlags(cmd.String("distribution")))
	}
	if err := checkNodeSizeFlags(cmd, distribution); err != nil {
		return createTarget{}, err
	}
	p.done("Platform %s, distribution %s (%s)", platform, distribution, mgmt.clusterRef)
	s, err := resolveAddSetup(ctx, cmd, deps)
	if err != nil {
		return createTarget{}, err
	}
	if err := checkSetupFlags(cmd, s); err != nil {
		return createTarget{}, err
	}
	if err := checkDistributionFlags(cmd, distribution, s); err != nil {
		return createTarget{}, err
	}
	t := createTarget{platform: platform, distribution: distribution, name: mgmt.mgmt, setup: s, add: true, mgmt: mgmt}
	if !s.hosted() {
		return t, nil
	}
	t.hostedName, err = resolveHostedName(ctx, cmd, deps, clusters, t.name)
	return t, err
}

// newClusterFlags returns the flags that create a new cluster with the
// distribution without a prompt: the distribution eks or aks implies the
// platform, openshift needs --platform.
func newClusterFlags(distribution string) string {
	if distribution == distributionOpenShift {
		return "--platform " + platformAWS + " --distribution " + distribution
	}
	return "--distribution " + distribution
}

// platformFlags returns the flags that create a new cluster on the platform
// without a prompt, expecting one of its distributions: openshift needs
// --platform, the distributions eks and aks imply it.
func platformFlags(platform string) string {
	var candidates []platformDistribution
	for _, d := range platformDistributions {
		if d.platform == platform {
			candidates = append(candidates, d)
		}
	}
	distributions := distributionsOf(candidates)
	flags := "--distribution " + orList(distributions)
	if slices.Contains(distributions, distributionOpenShift) {
		flags = "--platform " + platform + " " + flags
	}
	return flags
}

// checkKnownPlatformDistribution fails for a --platform or --distribution
// value that is not one of the known ones.
func checkKnownPlatformDistribution(cmd *cli.Command) error {
	platform, distribution := cmd.String("platform"), cmd.String("distribution")
	if cmd.IsSet("platform") && !slices.Contains(platformsOf(platformDistributions), platform) {
		return fmt.Errorf("unknown platform %q, expected %s", platform, orList(platformsOf(platformDistributions)))
	}
	if cmd.IsSet("distribution") && !slices.Contains(distributionsOf(platformDistributions), distribution) {
		return fmt.Errorf("unknown distribution %q, expected %s", distribution, orList(distributionsOf(platformDistributions)))
	}
	return nil
}

// resolveNewTarget resolves the platform, distribution, setup and names of
// new clusters.
func resolveNewTarget(ctx context.Context, cmd *cli.Command, deps Deps, clusters clusterList, st state) (createTarget, error) {
	pd, err := resolvePlatformDistribution(ctx, cmd, deps)
	if err != nil {
		return createTarget{}, err
	}
	if err := checkNodeSizeFlags(cmd, pd.distribution); err != nil {
		return createTarget{}, err
	}
	s, err := resolveSetup(ctx, cmd, deps, st)
	if err != nil {
		return createTarget{}, err
	}
	if err := checkSetupFlags(cmd, s); err != nil {
		return createTarget{}, err
	}
	if err := checkDistributionFlags(cmd, pd.distribution, s); err != nil {
		return createTarget{}, err
	}
	name := ""
	if user := os.Getenv("USER"); user != "" {
		name = pd.defaultClusterName(user, platformDistributions)
		if prompts(cmd, deps) {
			name = firstFreeName(clusters, name)
		}
	}
	name, err = resolveNewName(ctx, cmd, deps, clusters, "name", s.clusterTitle()+" name", managementCluster, name)
	if err != nil {
		return createTarget{}, err
	}
	t := createTarget{platform: pd.platform, distribution: pd.distribution, name: name, setup: s}
	if !s.hosted() {
		return t, nil
	}
	t.hostedName, err = resolveHostedName(ctx, cmd, deps, clusters, name)
	return t, err
}

// firstFreeName returns base unless a cluster uses it, and the first free of
// base-2, base-3, ... otherwise, so that a prompt offers a name to a user who
// creates a further cluster of the same platform and distribution.
func firstFreeName(clusters clusterList, base string) string {
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		if _, found := clusters.find(name); !found {
			return name
		}
	}
}

// resolvePlatformDistribution returns the platform and distribution of new
// clusters from the flags. What the flags leave open it asks for in one
// prompt if it may prompt, which offers the combinations that match the
// flags, and fails otherwise: without a prompt nothing is defaulted, the
// distribution eks or aks implies the platform, openshift needs --platform.
func resolvePlatformDistribution(ctx context.Context, cmd *cli.Command, deps Deps) (platformDistribution, error) {
	candidates, err := matchingPlatformDistributions(cmd)
	if err != nil {
		return platformDistribution{}, err
	}
	if prompts(cmd, deps) {
		if len(candidates) == 1 {
			return candidates[0], nil
		}
		return promptPlatformDistribution(ctx, candidates)
	}
	switch {
	case cmd.IsSet("platform") && !cmd.IsSet("distribution"):
		return platformDistribution{}, fmt.Errorf("--distribution is required with --platform %s, expected %s", cmd.String("platform"), orList(distributionsOf(candidates)))
	case !cmd.IsSet("distribution"):
		return platformDistribution{}, fmt.Errorf("--distribution is required, expected %s", orList(distributionsOf(platformDistributions)))
	case !cmd.IsSet("platform") && cmd.String("distribution") == distributionOpenShift:
		return platformDistribution{}, fmt.Errorf("--distribution %s needs --platform, expected %s", distributionOpenShift, orList(platformsOf(candidates)))
	}
	return candidates[0], nil
}

// matchingPlatformDistributions returns the combinations that match the
// --platform and --distribution flags, and fails for values that are unknown
// or do not combine.
func matchingPlatformDistributions(cmd *cli.Command) ([]platformDistribution, error) {
	if err := checkKnownPlatformDistribution(cmd); err != nil {
		return nil, err
	}
	platform, distribution := cmd.String("platform"), cmd.String("distribution")
	var candidates []platformDistribution
	for _, d := range platformDistributions {
		if (!cmd.IsSet("platform") || d.platform == platform) && (!cmd.IsSet("distribution") || d.distribution == distribution) {
			candidates = append(candidates, d)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("--distribution %s is not supported on --platform %s, expected %s", distribution, platform, orList(combinations(platformDistributions)))
	}
	return candidates, nil
}

// promptPlatformDistribution asks for one of the combinations.
func promptPlatformDistribution(ctx context.Context, choices []platformDistribution) (platformDistribution, error) {
	var options []huh.Option[platformDistribution]
	for _, d := range choices {
		options = append(options, huh.NewOption(d.label(), d))
	}
	selected := choices[0]
	err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[platformDistribution]().Title("Platform").Options(options...).Value(&selected),
	)).RunWithContext(ctx)
	return selected, err
}

// distributionsOf returns the distinct distributions of the combinations.
func distributionsOf(ds []platformDistribution) []string {
	return distinct(ds, func(d platformDistribution) string { return d.distribution })
}

// platformsOf returns the distinct platforms of the combinations.
func platformsOf(ds []platformDistribution) []string {
	return distinct(ds, func(d platformDistribution) string { return d.platform })
}

func distinct(ds []platformDistribution, key func(platformDistribution) string) []string {
	var names []string
	for _, d := range ds {
		if !slices.Contains(names, key(d)) {
			names = append(names, key(d))
		}
	}
	return names
}

// combinations returns the combinations as in error messages.
func combinations(ds []platformDistribution) []string {
	var names []string
	for _, d := range ds {
		names = append(names, d.String())
	}
	return names
}

// orList joins items as in "a, b or c".
func orList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}

// resolveHostedName returns the name of a new hosted cluster of the
// management cluster mgmt, by default the first free <mgmt>-hosted with the
// name of the management cluster shortened to fit maxClusterNameLength.
func resolveHostedName(ctx context.Context, cmd *cli.Command, deps Deps, clusters clusterList, mgmt string) (string, error) {
	name := defaultHostedName(mgmt, 1)
	for i := 2; ; i++ {
		if _, found := clusters.find(name); !found {
			break
		}
		name = defaultHostedName(mgmt, i)
	}
	ref := func(name string) clusterRef { return hostedCluster(mgmt, name) }
	name, err := resolveNewName(ctx, cmd, deps, clusters, "hosted-name", "Hosted cluster name", ref, name)
	if err != nil {
		return "", err
	}
	if name == mgmt {
		return "", fmt.Errorf("--hosted-name %s equals --name, choose another --hosted-name", name)
	}
	return name, nil
}

// defaultHostedName returns <mgmt>-hosted for n = 1 and
// <mgmt>-hosted-<n> for further hosted clusters. It shortens mgmt, without
// a trailing hyphen, so that the name has at most maxClusterNameLength
// characters.
func defaultHostedName(mgmt string, n int) string {
	suffix := "-hosted"
	if n > 1 {
		suffix += "-" + strconv.Itoa(n)
	}
	prefix := mgmt[:min(len(mgmt), maxClusterNameLength-len(suffix))]
	return strings.TrimRight(prefix, "-") + suffix
}

// resolveNewName returns the name of a cluster to create from the flag, or
// asks for it if it may prompt, prefilled with the default. ref names the
// cluster to create. It fails for names of existing clusters.
func resolveNewName(ctx context.Context, cmd *cli.Command, deps Deps, clusters clusterList, flag, title string, ref func(string) clusterRef, name string) (string, error) {
	validate := func(name string) error {
		if err := checkClusterName(name); err != nil {
			return err
		}
		return checkNewName(clusters, ref(name), flag)
	}
	// validateFlag names the flag that sets the name or its default.
	validateFlag := func(name string) error {
		if err := checkClusterName(name); err != nil {
			return fmt.Errorf("--%s %q: %w", flag, name, err)
		}
		return checkNewName(clusters, ref(name), flag)
	}
	if cmd.IsSet(flag) {
		name = cmd.String(flag)
		if name == "" {
			return "", fmt.Errorf("--%s must not be empty", flag)
		}
		return name, validateFlag(name)
	}
	if prompts(cmd, deps) {
		err := huh.NewForm(huh.NewGroup(
			huh.NewInput().Title(title).Value(&name).Validate(func(s string) error {
				if err := requireValue(s); err != nil {
					return err
				}
				return validate(s)
			}),
		)).RunWithContext(ctx)
		return name, err
	}
	return name, validateFlag(name)
}

// checkClusterName fails unless name has lowercase letters, digits and
// hyphens and starts with a letter or digit, and has at most
// maxClusterNameLength characters. A management cluster's name is a label of
// its External DNS zone, which Route53 stores in lowercase, so names that
// differ only in case would share that zone, and EKS rejects other
// characters in the name of a cluster.
func checkClusterName(name string) error {
	switch {
	case !validClusterName.MatchString(name):
		return fmt.Errorf("cluster names are lowercase letters, digits and hyphens, starting with a letter or digit, %q is not", name)
	case len(name) > maxClusterNameLength:
		return fmt.Errorf("cluster names have at most %d characters, %q has %d", maxClusterNameLength, name, len(name))
	}
	return nil
}

// checkNewName fails if a cluster with the name of c exists, whatever the
// case of the name in its record, as clusters recorded by earlier versions
// may have uppercase names that share DNS records with the lowercase name. A
// cluster whose creation never started has no record and may be created
// again.
func checkNewName(clusters clusterList, c clusterRef, flag string) error {
	i := slices.IndexFunc(clusters, func(existing storedCluster) bool { return strings.EqualFold(existing.name(), c.name()) })
	if i < 0 {
		return nil
	}
	existing := clusters[i]
	switch {
	case !existing.recorded && existing.clusterRef == c:
		return nil
	case !existing.installed():
		return incompleteError(existing.clusterRef, existing.record.Phase)
	case flag == "name":
		return fmt.Errorf("%s exists, add to it with --cluster %s or choose another --name", existing.name(), existing.name())
	default:
		return fmt.Errorf("%s exists, choose another --%s", existing.name(), flag)
	}
}

// creates reports whether the run creates a cluster, which the release
// applies to.
func (t createTarget) creates() bool {
	return !t.add || t.setup.hosted()
}

// checkFlags fails for flags that differ from the values the record of the
// existing cluster holds, for the size flags of the management cluster, and
// for --release if the run creates no cluster.
func (t createTarget) checkFlags(cmd *cli.Command) error {
	if !t.add {
		return nil
	}
	for _, flag := range []string{"instance-type", "workers"} {
		if cmd.IsSet(flag) {
			return fmt.Errorf("--%s only applies to new clusters, create one with --name", flag)
		}
	}
	for _, f := range []struct{ flag, recorded string }{
		{"region", t.mgmt.record.Region},
		{"base-domain", t.mgmt.record.BaseDomain},
		{"pull-secret", t.mgmt.record.PullSecret},
	} {
		if !cmd.IsSet(f.flag) || f.recorded == "" {
			continue
		}
		value, err := expandHome(cmd.String(f.flag))
		if err != nil {
			return err
		}
		if value != f.recorded {
			return fmt.Errorf("--%s %s differs from %s of %s", f.flag, cmd.String(f.flag), f.recorded, t.mgmt.clusterRef)
		}
	}
	if cmd.IsSet("release") && !t.creates() {
		return fmt.Errorf("--release only applies to clusters this run creates, %s exists", t.mgmt.clusterRef)
	}
	return nil
}
