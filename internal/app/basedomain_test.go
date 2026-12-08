package app_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/linkvt/hyperctl/internal/azureaccount"
)

func TestCreateDetectsTheOnlyPublicZoneAsBaseDomain(t *testing.T) {
	env := newTestEnv(t)
	env.aws.publicZones = []string{"detected.example.com"}

	out := env.run(t, env.awsDetectArgs()...)

	if got := env.installConfigBaseDomain(t); got != "detected.example.com" {
		t.Errorf("base domain: got %q, want detected.example.com", got)
	}
	if !strings.Contains(out, "detected.example.com") {
		t.Errorf("expected the output to name the detected base domain, got:\n%s", out)
	}
}

func TestCreateIgnoresZonesBelowOtherZones(t *testing.T) {
	env := newTestEnv(t)
	env.aws.publicZones = []string{"tester-eks.example.com", "example.com"}

	env.run(t, env.awsDetectArgs()...)

	if got := env.installConfigBaseDomain(t); got != "example.com" {
		t.Errorf("base domain: got %q, want example.com", got)
	}
}

func TestCreateFailsWithSeveralPublicZonesWithoutPrompt(t *testing.T) {
	env := newTestEnv(t)
	env.aws.publicZones = []string{"example.org", "example.com"}

	_, err := env.runErr(t, env.awsDetectArgs()...)

	if err == nil || !strings.Contains(err.Error(), "--base-domain") || !strings.Contains(err.Error(), "example.com, example.org") {
		t.Errorf("expected an error asking for --base-domain and listing the zones, got %v", err)
	}
	if got := len(env.images.creates); got != 0 {
		t.Errorf("expected no installer call, got %d", got)
	}
}

func TestCreateFailsWithoutPublicZone(t *testing.T) {
	env := newTestEnv(t)
	env.aws.publicZones = nil

	_, err := env.runErr(t, env.awsDetectArgs()...)

	if err == nil || !strings.Contains(err.Error(), "no public DNS zone") || !strings.Contains(err.Error(), "--base-domain") {
		t.Errorf("expected an error about the missing zone, got %v", err)
	}
}

func TestCreateFailsWhenListingZonesFails(t *testing.T) {
	env := newTestEnv(t)
	env.aws.publicZonesErr = errors.New("access denied")

	_, err := env.runErr(t, env.awsDetectArgs()...)

	if err == nil || !strings.Contains(err.Error(), "access denied") || !strings.Contains(err.Error(), "--base-domain") {
		t.Errorf("expected the cause and --base-domain, got %v", err)
	}
}

// TestCreateDoesNotDetectBaseDomainForEmptyFlag expects an empty
// --base-domain to be a value like any other flag, not a request to detect.
func TestCreateDoesNotDetectBaseDomainForEmptyFlag(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, append(env.awsDetectArgs(), "--base-domain", "")...)

	if err == nil || !strings.Contains(err.Error(), "missing required values: --base-domain") {
		t.Errorf("expected a missing --base-domain error, got %v", err)
	}
	if slices.Contains(env.aws.operations, any(listedPublicZones{})) {
		t.Error("expected no zone listing")
	}
}

func TestCreateDoesNotListZonesForKnownBaseDomain(t *testing.T) {
	tests := map[string]struct {
		setup func(t *testing.T, env *testEnv) []string
		want  string
	}{
		"flag": {
			setup: func(_ *testing.T, env *testEnv) []string {
				return append(env.awsDetectArgs(), "--base-domain", "flag.example.com")
			},
			want: "flag.example.com",
		},
		"config file": {
			setup: func(t *testing.T, env *testEnv) []string {
				configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
				mustMkdir(t, filepath.Dir(configPath))
				writeFile(t, configPath, "baseDomain: config.example.com\n", 0o600)
				return env.awsDetectArgs()
			},
			want: "config.example.com",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)

			env.run(t, tc.setup(t, env)...)

			if got := env.installConfigBaseDomain(t); got != tc.want {
				t.Errorf("base domain: got %q, want %q", got, tc.want)
			}
			if slices.Contains(env.aws.operations, any(listedPublicZones{})) {
				t.Error("expected no zone listing")
			}
		})
	}
}

func TestCreateAddingToClusterDoesNotListZones(t *testing.T) {
	env := newTestEnv(t)
	env.run(t, "create", "--distribution", "eks", "--platform", "aws",
		"--release", "5.1.0-ec.0", "--region", "eu-central-1", "--base-domain", "example.com",
		"--name", "test-mgmt", "--pull-secret", env.pullSecret, "--setup", "management")

	env.run(t, "create", "--cluster", "test-mgmt", "--setup", "hosted", "--yes")

	if slices.Contains(env.aws.operations, any(listedPublicZones{})) {
		t.Error("expected the base domain of the management cluster, not a zone listing")
	}
}

func TestCreateAzureDetectsTheBaseDomainAndItsResourceGroup(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{
		{Name: "detected.example.com", ResourceGroup: "dns-group"},
		{Name: "below.detected.example.com", ResourceGroup: "other-group"},
	}

	env.createAzureClusters(t)

	infra := single(t, env.hypershift.azureInfras).params
	if infra.BaseDomain != "detected.example.com" || infra.DNSZoneResourceGroup != "dns-group" {
		t.Errorf("base domain and resource group: got %q in %q, want detected.example.com in dns-group", infra.BaseDomain, infra.DNSZoneResourceGroup)
	}
	if got := env.azure.dnsRecords["dns-group/detected.example.com"]; len(got) != 1 || got[0].Name != "tester-hyperctl" {
		t.Errorf("expected the delegation of the shared DNS zone in the detected zone, got %v", got)
	}
}

func TestCreateAzureFindsTheResourceGroupOfTheBaseDomainFlag(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{
		{Name: "one.example.com", ResourceGroup: "group-one"},
		{Name: "two.example.com", ResourceGroup: "group-two"},
	}

	env.run(t, append(env.azureCreateArgs(), "--base-domain", "two.example.com")...)

	if got := single(t, env.hypershift.azureInfras).params.DNSZoneResourceGroup; got != "group-two" {
		t.Errorf("resource group: got %q, want group-two", got)
	}
}

func TestCreateAzureFailsForBaseDomainWithoutZone(t *testing.T) {
	env := newTestEnv(t)

	_, err := env.runErr(t, append(env.azureCreateArgs(), "--base-domain", "missing.example.com")...)

	if err == nil || !strings.Contains(err.Error(), "missing.example.com") || !strings.Contains(err.Error(), "baseDomainResourceGroup") {
		t.Errorf("expected an error naming the base domain and the config key, got %v", err)
	}
	if len(env.azure.aksClusters) != 0 {
		t.Errorf("expected no AKS cluster, got %v", env.azure.aksClusters)
	}
}

func TestCreateAzureFailsWithSeveralPublicZonesWithoutPrompt(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{
		{Name: "one.example.com", ResourceGroup: "group-one"},
		{Name: "two.example.com", ResourceGroup: "group-two"},
	}

	_, err := env.runErr(t, env.azureCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "--base-domain") || !strings.Contains(err.Error(), "one.example.com, two.example.com") {
		t.Errorf("expected an error asking for --base-domain and listing the zones, got %v", err)
	}
	if len(env.azure.aksClusters) != 0 {
		t.Errorf("expected no AKS cluster, got %v", env.azure.aksClusters)
	}
}

func TestCreateAzureFailsWhenListingZonesFails(t *testing.T) {
	env := newTestEnv(t)
	env.azure.dnsZonesErr = errors.New("access denied")

	_, err := env.runErr(t, env.azureCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "access denied") || !strings.Contains(err.Error(), "--base-domain") {
		t.Errorf("expected the cause and --base-domain, got %v", err)
	}
	if len(env.azure.aksClusters) != 0 {
		t.Errorf("expected no AKS cluster, got %v", env.azure.aksClusters)
	}
}

func TestCreateAzureDoesNotListZonesWithConfiguredBaseDomain(t *testing.T) {
	env := newTestEnv(t)
	configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
	mustMkdir(t, filepath.Dir(configPath))
	writeFile(t, configPath, `azure:
  baseDomain: configured.example.com
  baseDomainResourceGroup: configured-group
`, 0o600)

	env.createAzureClusters(t)

	infra := single(t, env.hypershift.azureInfras).params
	if infra.BaseDomain != "configured.example.com" || infra.DNSZoneResourceGroup != "configured-group" {
		t.Errorf("base domain and resource group: got %q in %q", infra.BaseDomain, infra.DNSZoneResourceGroup)
	}
	if env.azure.dnsZoneListings != 0 {
		t.Errorf("expected no zone listing, got %d", env.azure.dnsZoneListings)
	}
}

func TestDestroySharedAzureResourcesWithoutConfigFindsTheBaseDomainZone(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{{Name: "detected.example.com", ResourceGroup: "dns-group"}}
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	env.azure.dnsRecords["dns-group/detected.example.com"] = append(env.azure.dnsRecords["dns-group/detected.example.com"], azureaccount.DNSRecord{Name: "unrelated", Type: "NS"})

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	got := env.azure.dnsRecords["dns-group/detected.example.com"]
	if len(got) != 1 || got[0].Name != "unrelated" {
		t.Errorf("expected only the delegation to be deleted, got %v", got)
	}
	if !slices.Contains(env.azure.deletedResourceGroups, "tester-hyperctl") {
		t.Errorf("expected the shared resource group to be deleted, got %v", env.azure.deletedResourceGroups)
	}
}

// TestDestroySharedAzureResourcesWithoutDNSZone expects a warning about the
// delegation that may remain, which a second run with the base domain deletes.
func TestDestroySharedAzureResourcesWithoutDNSZone(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	delete(env.azure.dnsZones, "tester-hyperctl/"+testAzureDNSZone)

	out := env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if !strings.Contains(out, "Not deleting the delegation") || !strings.Contains(out, "azure.baseDomain") {
		t.Errorf("expected a warning about the delegation, got:\n%s", out)
	}
	if !slices.Contains(env.azure.deletedResourceGroups, "tester-hyperctl") {
		t.Errorf("expected the shared resource group to be deleted, got %v", env.azure.deletedResourceGroups)
	}
	configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
	mustMkdir(t, filepath.Dir(configPath))
	writeFile(t, configPath, "azure:\n  baseDomain: "+testAzureBaseDomain+"\n", 0o600)

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if got := env.azure.dnsRecords["os4-common/"+testAzureBaseDomain]; len(got) != 0 {
		t.Errorf("expected the delegation to be deleted by the second run, got %v", got)
	}
}

func TestDestroySharedAzureResourcesWarnsForConfiguredBaseDomainWithoutZone(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
	mustMkdir(t, filepath.Dir(configPath))
	writeFile(t, configPath, "azure:\n  baseDomain: gone.example.com\n", 0o600)

	out := env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if !strings.Contains(out, "no public DNS zone gone.example.com") {
		t.Errorf("expected a warning about the missing zone, got:\n%s", out)
	}
	if !slices.Contains(env.azure.deletedResourceGroups, "tester-hyperctl") {
		t.Errorf("expected the shared resource group to be deleted, got %v", env.azure.deletedResourceGroups)
	}
}

// TestDestroySharedAzureResourcesIgnoresResourceGroupWithoutBaseDomain expects
// a configured resource group not to apply to the base domain found from the
// DNS zone, as it belongs to the configured base domain.
func TestDestroySharedAzureResourcesIgnoresResourceGroupWithoutBaseDomain(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{{Name: "detected.example.com", ResourceGroup: "dns-group"}}
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
	mustMkdir(t, filepath.Dir(configPath))
	writeFile(t, configPath, "azure:\n  baseDomainResourceGroup: other-group\n", 0o600)

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if got := env.azure.dnsRecords["dns-group/detected.example.com"]; len(got) != 0 {
		t.Errorf("expected the delegation to be deleted in the resource group of the zone, got %v", got)
	}
}

// TestDestroySharedAzureResourcesFindsExternalDNSZoneBesideBaseZone expects
// the base domain zone in the shared resource group not to be taken for the
// External DNS zone.
func TestDestroySharedAzureResourcesFindsExternalDNSZoneBesideBaseZone(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{{Name: "detected.example.com", ResourceGroup: "tester-hyperctl"}}
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if got := env.azure.dnsRecords["tester-hyperctl/detected.example.com"]; len(got) != 0 {
		t.Errorf("expected the delegation to be deleted, got %v", got)
	}
}

// TestDestroySharedAzureResourcesFindsExternalDNSZoneIgnoringCaseOfResourceGroup
// expects the resource group of the zone to match whatever its casing.
func TestDestroySharedAzureResourcesFindsExternalDNSZoneIgnoringCaseOfResourceGroup(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	delete(env.azure.dnsZones, "tester-hyperctl/"+testAzureDNSZone)
	env.azure.dnsZones["TESTER-HYPERCTL/"+testAzureDNSZone] = true

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if got := env.azure.dnsRecords["os4-common/"+testAzureBaseDomain]; len(got) != 0 {
		t.Errorf("expected the delegation to be deleted, got %v", got)
	}
}

func TestDestroySharedAzureResourcesFailsWithSeveralExternalDNSZones(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	env.azure.dnsZones["tester-hyperctl/other."+testAzureBaseDomain] = true
	deleted := len(env.azure.deletedResourceGroups)

	_, err := env.runErr(t, "destroy", "shared", "--platform", "azure", "--yes")

	if err == nil || !strings.Contains(err.Error(), "azure.dnsZone") || !strings.Contains(err.Error(), "other."+testAzureBaseDomain+", "+testAzureDNSZone) {
		t.Errorf("expected an error naming both zones and azure.dnsZone, got %v", err)
	}
	if got := env.azure.deletedResourceGroups[deleted:]; len(got) != 0 {
		t.Errorf("expected nothing deleted, got %v", got)
	}
}

func TestCreateAzureFailsForBaseDomainInSeveralResourceGroups(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{
		{Name: "example.com", ResourceGroup: "group-b"},
		{Name: "example.com", ResourceGroup: "group-a"},
	}

	_, err := env.runErr(t, env.azureCreateArgs()...)

	if err == nil || !strings.Contains(err.Error(), "group-a, group-b") || !strings.Contains(err.Error(), "azure.baseDomainResourceGroup") {
		t.Errorf("expected an error naming both groups and the config key, got %v", err)
	}
	if len(env.azure.aksClusters) != 0 {
		t.Errorf("expected no AKS cluster, got %v", env.azure.aksClusters)
	}
}

// TestAzureConfiguredResourceGroupChoosesAmongSeveral expects create and
// destroy shared to use the configured group for a zone name that exists in
// several groups.
func TestAzureConfiguredResourceGroupChoosesAmongSeveral(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{
		{Name: "example.com", ResourceGroup: "group-a"},
		{Name: "example.com", ResourceGroup: "group-b"},
	}
	configPath := filepath.Join(env.home, ".config", "hyperctl", "config.yaml")
	mustMkdir(t, filepath.Dir(configPath))
	writeFile(t, configPath, "azure:\n  baseDomainResourceGroup: group-b\n", 0o600)
	env.createAzureClusters(t)
	if got := single(t, env.hypershift.azureInfras).params.DNSZoneResourceGroup; got != "group-b" {
		t.Fatalf("resource group of create: got %q, want group-b", got)
	}
	env.run(t, "destroy", "--yes")

	env.run(t, "destroy", "shared", "--platform", "azure", "--yes")

	if got := env.azure.dnsRecords["group-b/example.com"]; len(got) != 0 {
		t.Errorf("expected the delegation in group-b to be deleted, got %v", got)
	}
}

func TestDestroySharedAzureResourcesFailsForBaseDomainInSeveralResourceGroups(t *testing.T) {
	env := newTestEnv(t)
	env.createAzureClusters(t)
	env.run(t, "destroy", "--yes")
	env.azure.baseZones = append(env.azure.baseZones, azureaccount.DNSZone{Name: testAzureBaseDomain, ResourceGroup: "other-group"})
	deleted := len(env.azure.deletedResourceGroups)

	_, err := env.runErr(t, "destroy", "shared", "--platform", "azure", "--yes")

	if err == nil || !strings.Contains(err.Error(), "os4-common, other-group") || !strings.Contains(err.Error(), "azure.baseDomainResourceGroup") {
		t.Errorf("expected an error naming both groups and the config key, got %v", err)
	}
	if got := env.azure.deletedResourceGroups[deleted:]; len(got) != 0 {
		t.Errorf("expected nothing deleted, got %v", got)
	}
}

func TestCreateAzureFindsTheResourceGroupIgnoringCase(t *testing.T) {
	env := newTestEnv(t)
	env.azure.baseZones = []azureaccount.DNSZone{{Name: "mixed.example.com", ResourceGroup: "dns-group"}}

	env.run(t, append(env.azureCreateArgs(), "--base-domain", "Mixed.Example.com")...)

	if got := single(t, env.hypershift.azureInfras).params.DNSZoneResourceGroup; got != "dns-group" {
		t.Errorf("resource group: got %q, want dns-group", got)
	}
}

// awsDetectArgs create an OpenShift cluster on AWS without a base domain.
func (e *testEnv) awsDetectArgs() []string {
	return []string{"create", "--distribution", "openshift", "--platform", "aws",
		"--release", "5.1.0-ec.0",
		"--region", "eu-central-1",
		"--name", "test-mgmt",
		"--pull-secret", e.pullSecret,
		"--yes",
	}
}

// installConfigBaseDomain returns the base domain of the install config of
// the first installer call.
func (e *testEnv) installConfigBaseDomain(t *testing.T) string {
	t.Helper()
	if len(e.images.creates) == 0 {
		t.Fatal("expected an installer call")
	}
	var installConfig struct {
		BaseDomain string `json:"baseDomain"`
	}
	if err := yaml.Unmarshal([]byte(e.images.creates[0].installConfig), &installConfig); err != nil {
		t.Fatalf("parsing install-config: %v", err)
	}
	return installConfig.BaseDomain
}
