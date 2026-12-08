# Configuration

## Precedence

For each value, the first one set wins:

1. Flag
2. Interactive prompt (prefilled with the value below)
3. Existing cluster, when adding to it: region, base domain, pull secret, release
4. Config file
5. Last used value: release, setup, region per platform
6. Detected value, the base domain from the DNS zones of the account
7. Built-in default, shown in `hyperctl create --help`

## Config file

`~/.config/hyperctl/config.yaml`, optional. hyperctl writes three kinds of keys itself: `sshKey` the first time `create` asks for an SSH key, `hypershift` when `create` asks for the binary's path or gets it with `--hypershift`, unless the file has one already, and the base domain when you choose it among several zones (see [Base domain](#base-domain)).

```yaml
pullSecret: ~/.openshift/pull-secret-latest.json
sshKey: ~/.ssh/id_ed25519.pub   # "" for no SSH key
hypershift: ~/repos/openshift/hypershift/bin/hypershift
region: eu-central-1
azure:
  location: germanywestcentral
```

| Key | Sets |
|---|---|
| `pullSecret` | Pull secret file |
| `sshKey` | SSH public key for node access, `""` for none |
| `hypershift` | Path of the `hypershift` binary |
| `region`, `baseDomain` | AWS region and [base domain](#base-domain) |
| `oidcBucket` | S3 bucket for the OIDC documents on AWS |
| `mgmtInstanceType`, `mgmtWorkers` | Size of new OpenShift clusters on AWS, EKS has no size |
| `azure.location`, `azure.baseDomain` | Azure location and [base domain](#base-domain) |
| `azure.baseDomainResourceGroup` | Resource group of the base domain's DNS zone, found from the zone if unset |
| `azure.resourceGroup`, `azure.oidcStorageAccount`, `azure.dnsZone` | Names of the [shared Azure resources](azure.md#shared-resources) |
| `azure.mgmtVMSize`, `azure.mgmtNodes` | Size of new AKS clusters |

## Base domain

Without a flag, an existing cluster or a config value, `create` takes the base domain from the public DNS zones of the account (AWS) or subscription (Azure).
Zones below another zone, such as the ones clusters create for themselves, don't count.

| Zones found | Terminal | `--yes` or no terminal |
|---|---|---|
| One | Prefilled | Used |
| Several | Choose one, saved to the config file | Fails, pass `--base-domain` or set `baseDomain` (`azure.baseDomain`) |
| None | Fails, create a zone or pass `--base-domain` | Same |

On Azure the resource group comes with the zone, unless `azure.baseDomainResourceGroup` is set.
Set it if the zone exists in several resource groups, `create` and `destroy shared` then use that group.
`destroy shared --platform azure` finds the zone the same way, from the External DNS zone it deletes.
Remove the saved `baseDomain` from the config file to detect it again, e.g. after switching accounts.
Set `azure.baseDomain` if `azure.dnsZone` is not directly below the base domain, as `destroy shared` may otherwise infer the wrong zone for the delegation.

## Directories

hyperctl follows the XDG Base Directory Specification on macOS and Linux, so `XDG_*_HOME` variables move these directories.

| Directory | Default | Content |
|---|---|---|
| Config | `~/.config/hyperctl` | `config.yaml` |
| Data | `~/.local/share/hyperctl` | Per cluster in `clusters/<name>`: record, install directory and kubeconfig; hosted clusters in `clusters/<name>/hosted/<hosted name>`. Azure credentials and signing key in `azure/`. |
| State | `~/.local/state/hyperctl` | `state.yaml`: current cluster, last used release, setup and regions |
| Cache | `~/.cache/hyperctl` | `openshift-install` binaries per release |

## hypershift binary

hyperctl takes `hypershift` from `--hypershift`, the config file or `PATH`. `create` saves a path from `--hypershift` to the config file as an absolute path if it has no `hypershift` yet, so that later commands such as `destroy` find the binary without the flag. `destroy` uses `--hypershift` for its run only. If none is found in a terminal, `create` asks for the path and saves it. Build the binary from [openshift/hypershift](https://github.com/openshift/hypershift) with `make build`, and rebuild it to pick up HyperShift changes; `hyperctl create --setup management` then updates the operator of an existing cluster.
