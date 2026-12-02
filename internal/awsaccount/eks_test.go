package awsaccount

import (
	"errors"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
)

func TestReplaceRejectedZones(t *testing.T) {
	subnet := func(zone string) EKSSubnet { return EKSSubnet{ID: "subnet-" + zone, Zone: zone} }
	tests := map[string]struct {
		subnets       []EKSSubnet
		validZones    []string
		availableZone []string
		wantKept      []EKSSubnet
		wantRejected  []EKSSubnet
		wantNewZones  []string
	}{
		"all zones valid": {
			subnets:       []EKSSubnet{subnet("a"), subnet("b"), subnet("c")},
			validZones:    []string{"a", "b", "c", "d"},
			availableZone: []string{"a", "b", "c", "d"},
			wantKept:      []EKSSubnet{subnet("a"), subnet("b"), subnet("c")},
		},
		"one rejected zone is replaced by the first free valid zone": {
			subnets:       []EKSSubnet{subnet("a"), subnet("b"), subnet("e")},
			validZones:    []string{"a", "b", "c", "d", "f"},
			availableZone: []string{"a", "b", "c", "d", "e", "f"},
			wantKept:      []EKSSubnet{subnet("a"), subnet("b")},
			wantRejected:  []EKSSubnet{subnet("e")},
			wantNewZones:  []string{"c"},
		},
		"zones the account cannot use are skipped": {
			subnets:       []EKSSubnet{subnet("a"), subnet("b"), subnet("e")},
			validZones:    []string{"a", "b", "c", "d"},
			availableZone: []string{"a", "b", "d", "e"},
			wantKept:      []EKSSubnet{subnet("a"), subnet("b")},
			wantRejected:  []EKSSubnet{subnet("e")},
			wantNewZones:  []string{"d"},
		},
		"fewer free valid zones than rejected subnets": {
			subnets:       []EKSSubnet{subnet("a"), subnet("e"), subnet("g")},
			validZones:    []string{"a", "b"},
			availableZone: []string{"a", "b", "e", "g"},
			wantKept:      []EKSSubnet{subnet("a")},
			wantRejected:  []EKSSubnet{subnet("e"), subnet("g")},
			wantNewZones:  []string{"b"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			kept, rejected, newZones := replaceRejectedZones(tc.subnets, tc.validZones, tc.availableZone)

			if !reflect.DeepEqual(kept, tc.wantKept) {
				t.Errorf("kept: got %v, want %v", kept, tc.wantKept)
			}
			if !reflect.DeepEqual(rejected, tc.wantRejected) {
				t.Errorf("rejected: got %v, want %v", rejected, tc.wantRejected)
			}
			if !reflect.DeepEqual(newZones, tc.wantNewZones) {
				t.Errorf("new zones: got %v, want %v", newZones, tc.wantNewZones)
			}
		})
	}
}

func TestIsRolePropagationError(t *testing.T) {
	const roleARN = "arn:aws:iam::123456789012:role/mgmt-eks-cluster"
	tests := map[string]struct {
		err  error
		want bool
	}{
		"invalid parameter naming the role": {
			err:  &ekstypes.InvalidParameterException{Message: aws.String("Role " + roleARN + " is invalid")},
			want: true,
		},
		"invalid parameter about something else": {
			err: &ekstypes.InvalidParameterException{Message: aws.String("Subnet is invalid")},
		},
		"other error naming the role": {
			err: &ekstypes.AccessDeniedException{Message: aws.String("Role " + roleARN + " is invalid")},
		},
		"plain error": {
			err: errors.New("boom"),
		},
		"no error": {},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := isRolePropagationError(tc.err, roleARN); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEKSAdminRole(t *testing.T) {
	tests := map[string]struct {
		roleARN     string
		want        string
		wantInvalid bool
	}{
		"role":            {roleARN: "arn:aws:iam::067514125763:role/test-eks-eks-cluster", want: "067514125763-admin"},
		"role with path":  {roleARN: "arn:aws:iam::067514125763:role/service-role/test-eks-eks-cluster", want: "067514125763-admin"},
		"other partition": {roleARN: "arn:aws-us-gov:iam::067514125763:role/test-eks-eks-cluster", want: "067514125763-admin"},
		"no ARN":          {roleARN: "test-eks-eks-cluster", wantInvalid: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := eksAdminRole(tc.roleARN)

			if (err != nil) != tc.wantInvalid {
				t.Fatalf("got error %v, want error %v", err, tc.wantInvalid)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
func TestEKSKubeconfig(t *testing.T) {
	got, err := eksKubeconfig("mgmt", "eu-central-1", "https://ABC.gr7.eu-central-1.eks.amazonaws.com", "Y2E=")
	if err != nil {
		t.Fatal(err)
	}

	want := `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Y2E=
    server: https://ABC.gr7.eu-central-1.eks.amazonaws.com
  name: mgmt
contexts:
- context:
    cluster: mgmt
    user: mgmt
  name: mgmt
current-context: mgmt
kind: Config
users:
- name: mgmt
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      args:
      - eks
      - get-token
      - --cluster-name
      - mgmt
      - --region
      - eu-central-1
      - --output
      - json
      command: aws
      interactiveMode: Never
`
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
