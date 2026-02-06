# wg-kube

A minimal Kubernetes controller that runs a WireGuard hub on a node with public
IP access. The controller watches for peer registrations via node annotations and
dynamically configures the local WireGuard interface.

## Architecture

```
Hub Node (public IP)
┌──────────────────────────────────────────┐
│  DaemonSet Pod (hostNetwork: true)       │
│  ┌────────────────────────────────────┐  │
│  │ wg-kube controller                 │  │
│  │  1. Creates wg0 via wg-quick       │  │
│  │  2. Watches node annotations       │  │
│  │  3. Reconfigures on peer changes   │  │
│  └────────────────────────────────────┘  │
└──────────────────────────────────────────┘
```

Peers self-register by labeling and annotating their own Kubernetes Node objects.
The controller detects these changes and reconfigures WireGuard accordingly.

## Quick Start

```bash
# Deploy to a cluster
kubectl apply -f deploy/namespace.yaml
kubectl apply -f deploy/rbac.yaml
kubectl apply -f deploy/daemonset.yaml

# Label a node as the WireGuard hub
kubectl label node <hub-node> wireguard.kube/hub=true
```

## CLI Flags

| Flag | Default | Description |
|---|---|---|
| `--annotation-prefix` | `wireguard.kube/` | Prefix for all annotations and labels |
| `--listen-port` | `51820` | WireGuard UDP listen port |
| `--address` | `100.96.0.1/32` | WireGuard interface address (CIDR) |
| `--allowed-ips` | _(same as `--address`)_ | CIDRs the hub advertises to spokes (published as annotation) |
| `--node-name` | `$NODE_NAME` | Kubernetes node name |
| `--interface` | `wg0` | WireGuard interface name |
| `--private-key-file` | _(generate new)_ | Path to existing private key file |
| `--endpoint` | _(auto-discover)_ | Override endpoint IP |
| `--kubeconfig` | _(in-cluster)_ | Path to kubeconfig for out-of-cluster use |

## Annotations and Labels

All keys use the configurable prefix (default `wireguard.kube/`).

### Labels

| Key | Applied To | Value | Description |
|---|---|---|---|
| `wireguard.kube/hub` | Hub node | `"true"` | Marks a node as the WireGuard hub. Set automatically by the controller on startup. Used as the DaemonSet `nodeSelector`. |
| `wireguard.kube/peer` | Peer node | `"true"` | Marks a node as a WireGuard peer. Must be set by the peer (or an external process) to register with the hub. |

### Annotations

| Key | Applied To | Required | Description |
|---|---|---|---|
| `wireguard.kube/public-key` | Hub node | Auto | The hub's WireGuard public key (base64). Set automatically by the controller on startup. Peers can read this to configure their own WireGuard tunnel. |
| `wireguard.kube/endpoint` | Hub node | Auto | The hub's WireGuard endpoint (`IP:port`). Set automatically by the controller from the node's ExternalIP. |
| `wireguard.kube/allowed-ips` | Hub node | Auto | CIDRs the hub advertises to spokes (defaults to `--address`). Spokes use this to configure which traffic routes through the hub. |
| `wireguard.kube/public-key` | Peer node | Yes | The peer's WireGuard public key (base64). Required for the controller to configure the peer. |
| `wireguard.kube/endpoint` | Peer node | No | The peer's WireGuard endpoint (`IP:port`). If omitted, the hub waits for the peer to initiate the connection. |
| `wireguard.kube/allowed-ips` | Peer node | No | Comma-separated CIDRs the peer is allowed to route (e.g., `10.0.0.0/24, 10.1.0.0/24`). Defaults to the peer node's `InternalIP/32` if not set. |

### Peer Registration Example

```bash
# Register a node as a WireGuard peer
kubectl label node my-peer-node wireguard.kube/peer=true
kubectl annotate node my-peer-node \
  wireguard.kube/public-key="aBcDeFgHiJkLmNoPqRsTuVwXyZ1234567890+abc=" \
  wireguard.kube/allowed-ips="10.0.1.0/24" \
  wireguard.kube/endpoint="203.0.113.10:51820"
```

### Reading Hub Info from a Peer

```bash
# Get the hub's public key and endpoint
kubectl get node <hub-node> -o jsonpath='{.metadata.annotations.wireguard\.kube/public-key}'
kubectl get node <hub-node> -o jsonpath='{.metadata.annotations.wireguard\.kube/endpoint}'
```

## Building

```bash
# Build locally
go build -o wg-kube .

# Build container image
docker build -t ghcr.io/<owner>/wg-kube:latest .
```

## Spoke Peer

The `spoke/wg-spoke.sh` script runs on a Kubernetes node to act as a WireGuard
spoke peer. It generates a key pair, registers itself via node annotations, then
discovers the hub node by label (`wireguard.kube/hub=true`) and polls it for its
public key and endpoint. When the hub config changes (or on first discovery), it
writes a local `wg-quick` config and restarts the interface.

```bash
# Run on a spoke node (requires wg, wg-quick, kubectl on the host)
export WG_ADDRESS=100.96.0.2/32
./spoke/wg-spoke.sh
```

| Environment Variable | Default | Description |
|---|---|---|
| `KUBECONFIG` | `/etc/kubernetes/kubelet.conf` | Path to kubeconfig |
| `NODE_NAME` | `$(hostname)` | This node's Kubernetes name |
| `WG_INTERFACE` | `wg0` | WireGuard interface name |
| `WG_ADDRESS` | `100.96.0.2/32` | Local WireGuard address (CIDR) |
| `WG_LISTEN_PORT` | `51820` | Local listen port |
| `WG_ALLOWED_IPS` | `$WG_ADDRESS` | CIDRs to advertise to hub |
| `HUB_ALLOWED_IPS` | _(hub's annotation)_ | CIDRs to route through the hub (overrides hub's `allowed-ips` annotation) |
| `ANNOTATION_PREFIX` | `wireguard.kube/` | Annotation/label prefix |
| `POLL_INTERVAL` | `10` | Seconds between hub polls |
| `WG_DAEMONIZE` | `false` | Fork the poll loop into the background so the script returns immediately (for cloud-init) |
| `WG_LOG_FILE` | `/var/log/wg-spoke.log` | Log file path when daemonized |

## Known Limitations

- Each peer change causes a brief WireGuard interface restart (`wg-quick down/up`),
  which disrupts connectivity for all existing peers (~100-500ms). This is because
  `wg syncconf` only updates the WireGuard cryptokey routing table without adding
  kernel routes for new peer `AllowedIPs`, so we fall back to a full interface
  cycle. This can be eliminated by either managing routes manually alongside
  `wg syncconf`, or by pre-routing a broad supernet at startup.
- The controller generates a new key pair on each startup unless `--private-key-file`
  is provided. For stable hub identity, mount a persistent key file.
