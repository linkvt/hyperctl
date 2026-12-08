# AWS

On AWS, hyperctl installs OpenShift clusters with `openshift-install`, creates EKS clusters and creates hosted clusters on both with `hypershift`. Pass the distribution with `--distribution openshift` or `eks`, see [Usage](usage.md#platform-and-distribution).

## Prerequisites

- An AWS IAM user's credentials. Temporary credentials, e.g. from `rh-aws-saml-login`, are rejected.
  - hyperctl and `openshift-install` use the default AWS credential chain (`AWS_PROFILE`, `AWS_*` variables, `~/.aws`).
  - With HyperShift, the operator writes OIDC documents to S3 and, on EKS, External DNS writes DNS records, both with the `[default]` profile of `~/.aws/credentials` (or `AWS_SHARED_CREDENTIALS_FILE`). That profile must hold the credentials of the same account as the ones hyperctl uses, and be IAM user credentials as well, see [Troubleshooting](troubleshooting.md#hypershift-and-the-default-aws-profile).
- OpenShift, and EKS with HyperShift: a public Route53 zone for the base domain. See [Base domain](configuration.md#base-domain) for how `create` finds it.
- OpenShift, and EKS with HyperShift: a pull secret.
- EKS: the `aws` CLI in `PATH`, and permission to create EKS clusters, VPCs and IAM roles. The kubeconfig of an EKS cluster gets its token from `aws eks get-token`, so use the cluster with the same AWS identity that created it, see [Troubleshooting](troubleshooting.md#eks-unauthorized).
- With HyperShift, the EC2 Spot service-linked role in the account. `create` checks for it and prints the command to create it if it's missing.

## EKS

`create` makes these per cluster, and `destroy` deletes them.

| Resource | Name | Created |
|---|---|---|
| VPC with an internet gateway and public subnets in up to three zones | `<name>` | always |
| Two IAM roles | `<name>-eks-cluster` and `<name>-eks-node` | always |
| EKS cluster with Auto Mode and a default StorageClass `gp3-csi` | `<name>` | always |
| Public Route53 zone, delegated from the base domain with an NS record | `<name>.<base-domain>` | with HyperShift |

The Route53 zone holds the API endpoints of the hosted clusters of the management cluster. `create` sets the negative caching time of its SOA record to 60 seconds, so that resolvers that looked up an endpoint before External DNS created it retry after a minute instead of 15. `destroy` deletes it with the cluster, after the hosted clusters, without asking again. If a zone with that name is left from a cluster that hyperctl doesn't know, `create` deletes it once you confirm, see [DNS leftovers](troubleshooting.md#dns-leftovers-on-aws).

Besides the IAM user that creates the cluster, the IAM role `<account-id>-admin`, if the account has it, gets cluster admin access, e.g. to use the EKS console after logging in with the SAML role. Access ends with the cluster.

Auto Mode starts and sizes the nodes itself, so there are no size options: `--instance-type` and `--workers` are rejected. Without HyperShift, the EKS cluster needs no release, pull secret or base domain, and `create` rejects these flags. With HyperShift they apply as on OpenShift, and so does `--oidc-bucket`.

## Cluster size

OpenShift clusters: the size prompt offers the standard OpenShift cluster (3 control plane and 3 worker nodes across the zones of the region) and compact clusters with 1 worker in one zone. `--workers 0` or `1` also makes a compact cluster.

Hosted clusters span the first two availability zones of the region. HyperShift creates a private and a public subnet and a NodePool of 1 node per zone, so the cluster starts with 2 workers, and hyperctl asks for a single NAT gateway. Karpenter can then fall back to the other zone when one has no capacity for an instance type.

## Shared resources

EKS clusters share nothing of their own. With HyperShift, on OpenShift and EKS, `create` creates an S3 bucket for the OIDC documents of hosted clusters if it's missing, by default `$USER-hypershift-oidc`. Its objects are publicly readable.

`hyperctl destroy shared --platform aws` deletes the bucket once it's empty. If it still holds documents, e.g. of hosted clusters created without hyperctl, it lists their infra IDs and keeps the bucket. The EC2 Spot service-linked role belongs to the whole account and is kept.
