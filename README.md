# kubectl-fetchctx

Kubectl plugin to fetch and merge a remote kubeconfig from a Kubernetes control plane node's `/etc/kubernetes/admin.conf`.

## Installation

```bash
make install  # installs to ~/bin/
```

Add `~/bin` to your PATH if needed. Verify installation:

```bash
kubectl plugin list | grep fetchctx
```

### From Release

Download the binary for your platform from the [releases page](https://github.com/rossigee/kubectl-fetchctx/releases) and place it in your PATH.

## Usage

```bash
kubectl fetchctx --hostname=<host> --cluster=<name> [--dry-run] [--verbose]
```

### Flags

| Flag | Required | Description |
|------|----------|-------------|
| `--hostname` | Yes | SSH target host (control plane node) |
| `--cluster` | Yes | Name for the cluster (replaces default 'kubernetes') |
| `--dry-run` | No | Preview changes without modifying config |
| `--verbose` | No | Enable verbose logging |

### Example

```bash
# Fetch and merge config from production cluster
kubectl fetchctx --hostname=k8s-master.example.com --cluster=prod

# Preview what would change
kubectl fetchctx --hostname=k8s-master.example.com --cluster=prod --dry-run
```

## How It Works

1. Backs up `~/.kube/config` to `~/.kube/config.bak-TIMESTAMP`
2. Fetches `/etc/kubernetes/admin.conf` via SSH (`ssh <host> sudo cat ...`)
3. Renames entries: `kubernetes` -> `<cluster>`, `kubernetes-admin` -> `kubernetes-admin@<cluster>`
4. If cluster already exists in local config, removes existing context/cluster/user
5. Merges the remote config into local `~/.kube/config`
6. Displays the added context

## Requirements

- SSH access to the control plane node with sudo privileges
- Go 1.23+ (for building from source)

## Development

```bash
# Build
make build

# Run tests
make test

# Format and vet
make lint

# Build and install locally
make install
```

## License

MIT
