# Troubleshooting

Most errors say what to do next. This page covers the cases that need more context.

## Where to look

- `hyperctl status` shows the phase of each cluster, whether the APIs respond, and the next step for incomplete clusters.
- Output of the wrapped tools is shown with a prefix, e.g. `[openshift-install]` or `[hypershift]`.
- The full `openshift-install` log: `~/.local/share/hyperctl/clusters/<name>/install/.openshift_install.log`.

## A create failed or was interrupted

```
previous installation of management cluster <name> did not complete, destroy it first
```

hyperctl doesn't resume a creation that didn't finish. Destroy the incomplete cluster, then run `create` again:

```sh
hyperctl destroy --cluster <name>
```

If only the hosted cluster failed, destroy the hosted cluster. The management cluster is kept and `create` adds a new hosted cluster to it.

## A destroy failed or was interrupted

```
previous destruction of management cluster <name> did not complete, destroy it again
```

The cluster stays in the `Destroying` phase with the record the retry needs: the pull secret, the infra ID and, for an Azure hosted cluster, its shared resources. Run `destroy` again. Repeating it is safe, also when the cloud resources are already gone.

## The management cluster is unreachable

`status` shows `API: unreachable`, typically because the cloud account's cleanup pruned the instances. Recreate the cluster with the command `hyperctl status` prints: it destroys the cluster and creates it again with the same name and distribution.

`destroy` still deletes the cloud resources of its hosted clusters, using the infra IDs that hyperctl recorded.

## A hosted cluster isn't finalized

`destroy` fails with `hostedcluster wasn't finalized, aborting delete` although the management cluster answers: it can't run the operator that removes the finalizers, typically because its nodes are gone.

`destroy --force` removes the finalizers and deletes the cloud resources by the infra ID that hyperctl recorded. Cleanup the operator would have done is skipped, so check the account for leftovers.

## The release image can't be pulled

`create` checks the pull secret before creating anything. For CI release images (`registry.ci.openshift.org`) it prints how to add a CI registry token to the pull secret:

1. Copy the `oc login` command for the CI cluster from the URL in the message and run it.
2. `oc registry login --registry registry.ci.openshift.org --to <pull secret>`

The token expires, so repeat this when the check fails again.

## AWS credentials are rejected

`hyperctl create`, `openshift-install` and the HyperShift operator need IAM user credentials. If you're in an `rh-aws-saml-login` shell, leave it and unset the `AWS_*` session variables. See [AWS prerequisites](aws.md#prerequisites).

## The base domain isn't found

`create` fails with `no public DNS zone found`, or can't list the zones: the account has no public Route53 zone or Azure DNS zone, or the login may not list them.
Create the zone or pass `--base-domain`.
With several zones and no terminal, `create` asks for `--base-domain` as well.
On Azure, a zone the login can't list, or a zone that exists in several resource groups, needs `azure.baseDomainResourceGroup` in the config file.
See [Base domain](configuration.md#base-domain).

## EKS: Unauthorized

The kubeconfig of an EKS cluster runs `aws eks get-token` with your current AWS credentials, and only the identity that created the cluster and the IAM role `<account-id>-admin` have access. `oc` or `kubectl` fail when the credentials are wrong:

| Error | Cause |
| --- | --- |
| `getting credentials: exec: executable aws failed with exit code 255` | The AWS profile doesn't exist, or no credentials are set. |
| `error: You must be logged in to the server (Unauthorized)` | The credentials belong to another identity or account. |

Use the credentials the cluster was created with, or log in as the `<account-id>-admin` role, which `create` grants cluster admin: either your usual `AWS_PROFILE` or `AWS_*` variables, or an `rh-aws-saml-login` shell of that role. The `aws` CLI must be in `PATH`.

## Name resolution of a hosted cluster fails right after create

On EKS, External DNS creates the DNS records of a hosted cluster after the cluster is created. A lookup before that is cached as "no such host" for up to a minute. Retry after a minute, if it keeps failing, flush the local DNS cache, which can hold the answer longer.

## HyperShift and the default AWS profile

The HyperShift operator and External DNS on EKS use the `[default]` profile of `~/.aws/credentials`, while hyperctl, `hypershift` and the kubeconfig of an EKS cluster use the credentials of your shell, e.g. `AWS_PROFILE`. Both must belong to the same AWS account, otherwise the OIDC documents or DNS records end up in another account than the clusters.

## EKS: hosted cluster doesn't become available

Hosted clusters on EKS need release 4.23 or later. Older releases lack fixes for EKS management clusters, and their hosted clusters don't become available: `create` waits for 45 minutes and fails. Destroy the hosted cluster and create it again with a newer `--release`.

## EKS: control plane pods are moved

Auto Mode consolidates the nodes of an EKS management cluster. After a hosted cluster is destroyed, it can evict the control plane pods of the other hosted clusters, including kube-apiserver. Their API can be unreachable for a minute or two. It recovers without action.

## DNS leftovers on AWS

Clusters whose instances were pruned can leave Route53 records behind, and they block a new cluster with the same name. This includes the zone `<name>.<base-domain>` of an EKS management cluster with HyperShift. Before creating clusters, and after destroying them, hyperctl lists the records of clusters with those names and deletes them once you confirm. Without a terminal, pass `--yes` to delete them.

## Hosted kubeconfig not available yet

The hosted cluster is still being created and hasn't published its kubeconfig yet. Wait and retry; `hyperctl kubeconfig` without `--cluster` prints the management cluster's kubeconfig meanwhile.

## An image override doesn't show up

- Push every build with a unique tag. Setting the same image again only restarts the pods, and nodes may run the cached image.
- The cluster must be able to pull the image.
- Overrides need the standalone karpenter-operator, which `create --standalone-karpenter-operator=false` turns off.

## Azure: service principal does not exist

```
service principal <id> of ~/.local/share/hyperctl/azure/credentials.json does not exist, delete the file to create a new one
```

Someone deleted the service principal, but its credentials file is still there. Delete the file; the next `create` creates a new service principal.

## Azure: VM size not offered or restricted

The location doesn't offer the VM size to your subscription. Pick another location with `--region` or another size with `--instance-type`.
