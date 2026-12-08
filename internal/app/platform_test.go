package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

// awsOptionsView and azureOptionsView are the options of a create run that
// the tests compare.
type awsOptionsView struct {
	region     string
	baseDomain string
	oidcBucket string
	size       openshiftSize
}

type azureOptionsView struct {
	region     string
	baseDomain string
	size       aksSize
}

func TestAWSCreateOptions(t *testing.T) {
	workers := 3
	tests := map[string]struct {
		args        []string
		st          state
		cfg         config
		user        string
		want        awsOptionsView
		wantMissing []string
	}{
		"built-in defaults": {
			user: "tester",
			want: awsOptionsView{region: "us-east-2", oidcBucket: "tester-hypershift-oidc", size: openshiftSize{"m6i.xlarge", 3}},
		},
		"from the config file": {
			user: "tester",
			cfg:  config{Region: "eu-west-1", BaseDomain: "config.example.com", OIDCBucket: "config-oidc", MgmtInstanceType: "m6i.xlarge", MgmtWorkers: &workers},
			want: awsOptionsView{region: "eu-west-1", baseDomain: "config.example.com", oidcBucket: "config-oidc", size: openshiftSize{"m6i.xlarge", 3}},
		},
		"last used region": {
			user: "tester",
			st:   state{LastRegions: lastRegions{AWS: "eu-north-1", Azure: "eastus"}},
			want: awsOptionsView{region: "eu-north-1", oidcBucket: "tester-hypershift-oidc", size: openshiftSize{"m6i.xlarge", 3}},
		},
		"flags override the config file": {
			args: []string{"--oidc-bucket", "flag-oidc", "--instance-type", "m6i.large", "--workers", "0"},
			user: "tester",
			cfg:  config{OIDCBucket: "config-oidc", MgmtInstanceType: "m6i.xlarge", MgmtWorkers: &workers},
			want: awsOptionsView{region: "us-east-2", oidcBucket: "flag-oidc", size: openshiftSize{"m6i.large", 0}},
		},
		"no OIDC bucket without USER": {
			want:        awsOptionsView{region: "us-east-2", size: openshiftSize{"m6i.xlarge", 3}},
			wantMissing: []string{"--oidc-bucket"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("USER", tc.user)
			aws := awsPlatform{deps: Deps{DefaultRegion: "us-east-2"}}
			run, err := aws.newCreate(parseCreateFlags(t, tc.args...), tc.st, tc.cfg, setupHosted, distributionOpenShift)
			if err != nil {
				t.Fatal(err)
			}
			r := run.(*awsOpenShiftCreate)
			got := awsOptionsView{region: r.defaultRegion(), baseDomain: r.defaultBaseDomain(), oidcBucket: r.oidcBucket, size: r.size}
			if got != tc.want {
				t.Errorf("options:\ngot:  %+v\nwant: %+v", got, tc.want)
			}
			if got := r.missing(); !slices.Equal(got, tc.wantMissing) {
				t.Errorf("missing: got %v, want %v", got, tc.wantMissing)
			}
		})
	}
}

func TestAWSEKSCreateOptions(t *testing.T) {
	tests := map[string]struct {
		args    []string
		setup   setup
		st      state
		cfg     config
		want    awsOptionsView
		wantErr string
	}{
		"built-in defaults": {
			setup: setupStandalone,
			want:  awsOptionsView{region: "us-east-2"},
		},
		"from the config file": {
			setup: setupStandalone,
			cfg:   config{Region: "eu-west-1", BaseDomain: "config.example.com", MgmtInstanceType: "m6i.xlarge"},
			want:  awsOptionsView{region: "eu-west-1", baseDomain: "config.example.com"},
		},
		"last used region": {
			setup: setupStandalone,
			st:    state{LastRegions: lastRegions{AWS: "eu-north-1"}},
			want:  awsOptionsView{region: "eu-north-1"},
		},
		"rejects the OIDC bucket": {
			args:    []string{"--oidc-bucket", "my-oidc"},
			setup:   setupStandalone,
			wantErr: "--oidc-bucket does not apply to setup standalone",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			aws := awsPlatform{deps: Deps{DefaultRegion: "us-east-2"}}
			run, err := aws.newCreate(parseCreateFlags(t, tc.args...), tc.st, tc.cfg, tc.setup, distributionEKS)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("expected an error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r := run.(*awsEKSCreate)
			got := awsOptionsView{region: r.defaultRegion(), baseDomain: r.defaultBaseDomain()}
			if got != tc.want {
				t.Errorf("options:\ngot:  %+v\nwant: %+v", got, tc.want)
			}
			if got := r.missing(); len(got) != 0 {
				t.Errorf("missing: got %v, want none", got)
			}
			if r.needsRelease() {
				t.Error("expected EKS without the operator to need no release")
			}
		})
	}
}

func TestAzureCreateOptions(t *testing.T) {
	tests := map[string]struct {
		args    []string
		st      state
		cfg     config
		want    azureOptionsView
		wantErr string
	}{
		"built-in defaults": {
			want: azureOptionsView{region: "westus3", size: aksSize{"Standard_D4s_v5", 3}},
		},
		"from the config file": {
			cfg:  config{Azure: azureConfig{Location: "eastus", BaseDomain: "azure.example.com", MgmtVMSize: "Standard_D8s_v5", MgmtNodes: 2}},
			want: azureOptionsView{region: "eastus", baseDomain: "azure.example.com", size: aksSize{"Standard_D8s_v5", 2}},
		},
		"last used location": {
			st:   state{LastRegions: lastRegions{AWS: "eu-north-1", Azure: "germanywestcentral"}},
			want: azureOptionsView{region: "germanywestcentral", size: aksSize{"Standard_D4s_v5", 3}},
		},
		"flags override the config file": {
			args: []string{"--instance-type", "Standard_D2s_v5", "--workers", "5"},
			cfg:  config{Azure: azureConfig{MgmtVMSize: "Standard_D8s_v5", MgmtNodes: 2}},
			want: azureOptionsView{region: "westus3", size: aksSize{"Standard_D2s_v5", 5}},
		},
		"rejects the OIDC bucket": {
			args:    []string{"--oidc-bucket", "my-oidc"},
			wantErr: "--oidc-bucket does not apply to azure",
		},
		"rejects the embedded karpenter-operator": {
			args:    []string{"--standalone-karpenter-operator=false"},
			wantErr: "requires the standalone karpenter-operator",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			run, err := azurePlatform{}.newCreate(parseCreateFlags(t, tc.args...), tc.st, tc.cfg, setupHosted, distributionAKS)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("expected an error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r := run.(*azureCreate)
			got := azureOptionsView{region: r.defaultRegion(), baseDomain: r.defaultBaseDomain(), size: r.size}
			if got != tc.want {
				t.Errorf("options:\ngot:  %+v\nwant: %+v", got, tc.want)
			}
			if got := r.missing(); len(got) != 0 {
				t.Errorf("missing: got %v, want none", got)
			}
		})
	}
}

func TestRememberBaseDomain(t *testing.T) {
	t.Setenv("USER", "tester")
	tests := map[string]struct {
		run  func(t *testing.T) platformCreate
		cfg  config
		want config
	}{
		"aws": {
			run: func(t *testing.T) platformCreate {
				run, err := awsPlatform{}.newCreate(parseCreateFlags(t), state{}, config{}, setupHosted, distributionOpenShift)
				if err != nil {
					t.Fatal(err)
				}
				return run
			},
			want: config{BaseDomain: "chosen.example.com"},
		},
		"azure saves only the domain": {
			run: func(t *testing.T) platformCreate {
				run, err := azurePlatform{}.newCreate(parseCreateFlags(t), state{}, config{}, setupHosted, distributionAKS)
				if err != nil {
					t.Fatal(err)
				}
				return run
			},
			cfg:  config{Azure: azureConfig{BaseDomainResourceGroup: "set-by-user"}},
			want: config{Azure: azureConfig{BaseDomain: "chosen.example.com", BaseDomainResourceGroup: "set-by-user"}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := tc.cfg

			tc.run(t).rememberBaseDomain(&cfg, "chosen.example.com")

			if cfg != tc.want {
				t.Errorf("got %+v, want %+v", cfg, tc.want)
			}
		})
	}
}

func TestAKSSizeChoices(t *testing.T) {
	preset := aksSize{"Standard_D4s_v5", 3}
	tests := map[string]struct {
		current aksSize
		want    []aksSize
	}{
		"preset": {
			current: preset,
			want:    []aksSize{preset},
		},
		"configured size besides the preset": {
			current: aksSize{"Standard_D8s_v5", 2},
			want:    []aksSize{preset, {"Standard_D8s_v5", 2}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := aksSizeChoices(tc.current); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// The prompt offers the combinations that match the flags.
func TestMatchingPlatformDistributions(t *testing.T) {
	tests := map[string]struct {
		args    []string
		want    []platformDistribution
		wantErr string
	}{
		"no flags": {
			want: []platformDistribution{{platformAWS, distributionOpenShift}, {platformAWS, distributionEKS}, {platformAzure, distributionAKS}},
		},
		"platform aws":     {args: []string{"--platform", "aws"}, want: []platformDistribution{{platformAWS, distributionOpenShift}, {platformAWS, distributionEKS}}},
		"platform azure":   {args: []string{"--platform", "azure"}, want: []platformDistribution{{platformAzure, distributionAKS}}},
		"distribution eks": {args: []string{"--distribution", "eks"}, want: []platformDistribution{{platformAWS, distributionEKS}}},
		"distribution aks": {args: []string{"--distribution", "aks"}, want: []platformDistribution{{platformAzure, distributionAKS}}},
		"openshift":        {args: []string{"--distribution", "openshift"}, want: []platformDistribution{{platformAWS, distributionOpenShift}}},
		"both":             {args: []string{"--platform", "aws", "--distribution", "eks"}, want: []platformDistribution{{platformAWS, distributionEKS}}},
		"contradiction":    {args: []string{"--platform", "azure", "--distribution", "eks"}, wantErr: "--distribution eks is not supported on --platform azure, expected aws/openshift, aws/eks or azure/aks"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := matchingPlatformDistributions(parseCreateFlags(t, tc.args...))

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("expected an error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// Without a prompt nothing is defaulted. With a prompt, a combination that
// the flags determine is not asked for.
func TestResolvePlatformDistribution(t *testing.T) {
	tests := map[string]struct {
		args        []string
		interactive bool
		want        platformDistribution
		wantErr     string
	}{
		"eks implies aws":                  {args: []string{"--yes", "--distribution", "eks"}, want: platformDistribution{platformAWS, distributionEKS}},
		"aks implies azure":                {args: []string{"--yes", "--distribution", "aks"}, want: platformDistribution{platformAzure, distributionAKS}},
		"openshift with platform":          {args: []string{"--yes", "--distribution", "openshift", "--platform", "aws"}, want: platformDistribution{platformAWS, distributionOpenShift}},
		"eks with platform":                {args: []string{"--yes", "--distribution", "eks", "--platform", "aws"}, want: platformDistribution{platformAWS, distributionEKS}},
		"nothing without a terminal":       {wantErr: "--distribution is required, expected openshift, eks or aks"},
		"nothing with yes":                 {args: []string{"--yes"}, interactive: true, wantErr: "--distribution is required"},
		"platform alone":                   {args: []string{"--yes", "--platform", "aws"}, wantErr: "--distribution is required with --platform aws, expected openshift or eks"},
		"azure alone":                      {args: []string{"--yes", "--platform", "azure"}, wantErr: "--distribution is required with --platform azure, expected aks"},
		"openshift without platform":       {args: []string{"--yes", "--distribution", "openshift"}, wantErr: "--distribution openshift needs --platform, expected aws"},
		"contradiction":                    {args: []string{"--yes", "--platform", "azure", "--distribution", "eks"}, wantErr: "--distribution eks is not supported on --platform azure"},
		"terminal: determined by the flag": {args: []string{"--distribution", "eks"}, interactive: true, want: platformDistribution{platformAWS, distributionEKS}},
		"terminal: openshift is aws":       {args: []string{"--distribution", "openshift"}, interactive: true, want: platformDistribution{platformAWS, distributionOpenShift}},
		"terminal: azure is aks":           {args: []string{"--platform", "azure"}, interactive: true, want: platformDistribution{platformAzure, distributionAKS}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := resolvePlatformDistribution(t.Context(), parseCreateFlags(t, tc.args...), Deps{Interactive: tc.interactive})

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("expected an error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// parseCreateFlags returns the create command with the flags parsed from
// args.
func parseCreateFlags(t *testing.T, args ...string) *cli.Command {
	t.Helper()
	cmd := createCommand(Deps{})
	var parsed *cli.Command
	cmd.Action = func(_ context.Context, c *cli.Command) error {
		parsed = c
		return nil
	}
	if err := cmd.Run(t.Context(), append([]string{"create"}, args...)); err != nil {
		t.Fatal(err)
	}
	return parsed
}
