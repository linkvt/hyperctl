# hyperctl

> [!NOTE]
> This code base is heavily AI-generated.
> It is a tool for Red Hat developers, tested only against the AWS account and Azure subscription of the autoscaling team. Expect to adjust it for other cloud accounts.

Interactive CLI that creates clusters for Karpenter development:

- A HyperShift management cluster with an AutoNode hosted cluster, or just parts of it
- On AWS (OpenShift or EKS management cluster) or Azure (AKS management cluster)
- Access to the hosted and the management cluster through one `KUBECONFIG`

![hyperctl create on AWS](docs/assets/create.webp)

<sub>`hyperctl create` of an AWS management cluster with an AutoNode hosted cluster. The run took an hour; the recording is shortened to a minute: waits are cut and long output of `openshift-install` and `hypershift` is skipped.</sub>

## Prerequisites

- Go, the version in [go.mod](go.mod)
- `oc`
- `hypershift`, built from [openshift/hypershift](https://github.com/openshift/hypershift) with `make build`. Not needed for clusters without HyperShift.
- The `aws` CLI for EKS clusters
- A pull secret, by default `~/.openshift/pull-secret-latest.json`. Not needed for an AKS or EKS cluster without HyperShift.

## Installation

```sh
go install github.com/linkvt/hyperctl@latest
# or a specific release
go install github.com/linkvt/hyperctl@v0.1.0
```

From a checkout: `make install`.
All install into `$(go env GOPATH)/bin`, which needs to be in `PATH`.

## Quick start

Before `create`, set up access to the cloud:

- **AWS:** static IAM user credentials, also in the `[default]` profile of `~/.aws/credentials`. Temporary credentials, e.g. from `rh-aws-saml-login`, don't work. [Details](docs/aws.md#prerequisites)
- **Azure:** `az login` to the subscription to use, with permission to create resource groups and AKS clusters, e.g. Contributor; for HyperShift also role assignments, e.g. Owner, and app registrations in Entra ID. [Details](docs/azure.md#prerequisites)

```sh
hyperctl create                           # asks for everything, takes about an hour on AWS
export KUBECONFIG=$(hyperctl kubeconfig)  # hosted and management cluster, hosted is current
oc get nodes
hyperctl status
hyperctl destroy
```

## Testing a Karpenter change

```sh
# Build and push your image with a unique tag, e.g. quay.io/<you>/karpenter-provider:<unique-tag>
hyperctl image karpenter-provider quay.io/<you>/karpenter-provider:<unique-tag>
hyperctl status                           # lists the overrides
hyperctl image karpenter-provider --reset # back to the release image
```

`karpenter-operator` overrides the operator the same way. Details: [Image overrides](docs/usage.md#image-overrides).

<details>
<summary>Recording: override both images and reset them</summary>

![hyperctl image](docs/assets/image.webp)

<sub>Waits shortened.</sub>

</details>

## Commands

| Command | Purpose |
|---|---|
| `hyperctl create` | Create a cluster, or add the HyperShift operator or a hosted cluster to one |
| `hyperctl list` | List the clusters, `*` marks the current one |
| `hyperctl use <name>` | Make a cluster the current one |
| `hyperctl status` | Show the current cluster and its management or hosted clusters |
| `hyperctl shell` | Open a shell that uses the kubeconfigs of the current cluster |
| `hyperctl exec <command>` | Run a command that uses the kubeconfigs of the current cluster |
| `export KUBECONFIG=$(hyperctl kubeconfig)` | Print the kubeconfig paths of the current cluster, for `KUBECONFIG` |
| `hyperctl image karpenter-operator <image>` | Override the karpenter-operator image of the hosted cluster |
| `hyperctl image karpenter-provider <image>` | Override the Karpenter image of the hosted cluster |
| `hyperctl destroy` | Destroy the current cluster |
| `hyperctl destroy shared --platform aws` | Destroy the shared resources of a platform, `aws` or `azure` |
| `hyperctl releases [stream]` | List OpenShift releases |
| `hyperctl cache clean` | Remove cached installer binaries |

`status`, `kubeconfig`, `shell`, `exec`, `image` and `destroy` act on another cluster with `--cluster <name>`. Flags and defaults: `hyperctl <command> --help`.

## Documentation

- [Concepts](docs/concepts.md): cluster model, names, current cluster, lifecycle
- [Usage](docs/usage.md): create, kubeconfig, status, image overrides, destroy
- [AWS](docs/aws.md) and [Azure](docs/azure.md): prerequisites, shared resources
- [Configuration](docs/configuration.md): config file, precedence, directories
- [Troubleshooting](docs/troubleshooting.md)
- [Contributing](CONTRIBUTING.md)
