package awsaccount

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/aws/smithy-go"
)

func TestSubnetZones(t *testing.T) {
	tests := map[string]struct {
		available []string
		existing  []string
		want      []string
	}{
		"no subnets, more zones than needed": {
			available: []string{"eu-west-1c", "eu-west-1a", "eu-west-1d", "eu-west-1b"},
			want:      []string{"eu-west-1a", "eu-west-1b", "eu-west-1c"},
		},
		"no subnets, as many zones as needed": {
			available: []string{"us-west-1b", "us-west-1a", "us-west-1c"},
			want:      []string{"us-west-1a", "us-west-1b", "us-west-1c"},
		},
		"no subnets, fewer zones than needed": {
			available: []string{"ca-west-1b", "ca-west-1a"},
			want:      []string{"ca-west-1a", "ca-west-1b"},
		},
		"one subnet, filled up to three": {
			available: []string{"a", "b", "c", "d", "e"},
			existing:  []string{"b"},
			want:      []string{"a", "b", "c"},
		},
		"subnets after a replacement are kept": {
			available: []string{"a", "b", "c", "d", "e"},
			existing:  []string{"a", "b", "d"},
			want:      []string{"a", "b", "d"},
		},
		"fewer zones than needed with a subnet": {
			available: []string{"a", "b"},
			existing:  []string{"b"},
			want:      []string{"a", "b"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := subnetZones(tc.available, tc.existing, 3)

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSubnetCIDR(t *testing.T) {
	tests := map[string]struct {
		available []string
		zone      string
		want      string
	}{
		"first zone":  {available: []string{"us-east-1a", "us-east-1b"}, zone: "us-east-1a", want: "10.0.0.0/20"},
		"later zone":  {available: []string{"us-east-1a", "us-east-1b", "us-east-1c"}, zone: "us-east-1c", want: "10.0.32.0/20"},
		"unsorted":    {available: []string{"us-east-1c", "us-east-1a", "us-east-1b"}, zone: "us-east-1b", want: "10.0.16.0/20"},
		"sixth zone":  {available: []string{"a", "b", "c", "d", "e", "f"}, zone: "f", want: "10.0.80.0/20"},
		"other zones": {available: []string{"a", "b", "c", "d", "e", "f"}, zone: "e", want: "10.0.64.0/20"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := subnetCIDR(tc.available, tc.zone)

			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestIsNotFound(t *testing.T) {
	tests := map[string]struct {
		err  error
		want bool
	}{
		"subnet":      {err: &smithy.GenericAPIError{Code: "InvalidSubnetID.NotFound"}, want: true},
		"wrapped":     {err: fmt.Errorf("deleting: %w", &smithy.GenericAPIError{Code: "InvalidVpcID.NotFound"}), want: true},
		"dependency":  {err: &smithy.GenericAPIError{Code: "DependencyViolation"}},
		"plain error": {err: errors.New("InvalidVpcID.NotFound")},
		"no error":    {},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := isNotFound(tc.err); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
