---
title: Installation
description: >-
  Install the network-operator CRDs and controller into a Kubernetes cluster.
---

# Installation

This page covers installing the operator so you can start authoring intent
resources. It assumes you have a Kubernetes cluster and `kubectl` configured for
it.

!!! note "Prerequisites"
    - A Kubernetes cluster with nodes running the network-operator agents /
      Containerized Routing Agent (CRA). In an HBN deployment this includes the
      CRA (FRR or 6WIND vSR) on each node.
    - `kubectl` access with cluster-admin (installing CRDs and RBAC).
    - For building from source: Go (see `go.mod`), `make`, and the toolchain
      dependencies listed in the repository `README`.
    - The foundation resources (`VRF`, `Network`) are typically created by an
      infrastructure provisioner. For a self-contained trial you can create them
      by hand — see the [Quick Start](quick-start.md).

## Container images

Official images are published to `ghcr.io/telekom`. The operator image is
`ghcr.io/telekom/das-schiff-network-operator`.

## Install CRDs

The custom resource definitions are built with Kustomize and applied with:

```bash
make install
```

This runs `kustomize build config/crd | kubectl apply -f -`. To remove them
again:

```bash
make uninstall
```

## Deploy the operator

Deploy the controller (and, where applicable, agents) with:

```bash
# Optionally override the image; defaults to ghcr.io/telekom/...:latest
make deploy IMG=ghcr.io/telekom/das-schiff-network-operator:<tag>
```

This runs `kustomize build config/default | kubectl apply -f -`. To remove it:

```bash
make undeploy
```

!!! tip "Webhooks and cert-manager"
    The intent API group ships validating/defaulting webhooks. If your cluster
    uses cert-manager for webhook certificates, install them with
    `make install-certs` (and `make uninstall-certs` to remove). Review
    `config/` for the exact overlays your environment needs.

### vSR agent: NETCONF host-key verification

`agent-cra-vsr` configures the vSR CRA over NETCONF/SSH. How the agent checks
the CRA's SSH host key is set with environment variables on the
`agent-cra-vsr` DaemonSet:

| Variable | Effect |
|----------|--------|
| `CRA_SSH_KNOWN_HOSTS` | Path to an OpenSSH `known_hosts` file. The CRA host key must match an entry in it, or the connection is refused. Must not be empty if set. |
| `CRA_SSH_INSECURE_IGNORE_HOST_KEY` | `true` disables host-key verification explicitly and cannot be combined with `CRA_SSH_KNOWN_HOSTS`. `false` requires `CRA_SSH_KNOWN_HOSTS`. |

If neither variable is set, the agent keeps the behaviour of earlier releases
(no host-key verification). Whenever verification is disabled, the agent logs a
warning at `error` level at startup. The manifest in `config/agent-cra-vsr` sets
`CRA_SSH_INSECURE_IGNORE_HOST_KEY=true`, because the CRA host key is specific
to each deployment and cannot be shipped with it.

To enable verification, mount a `known_hosts` file into the agent, set
`CRA_SSH_KNOWN_HOSTS` to its path and remove
`CRA_SSH_INSECURE_IGNORE_HOST_KEY`. Entries for a non-standard port use the
`[host]:port` form, e.g. `ssh-keyscan -p 830 169.254.33.1` prints
`[169.254.33.1]:830 <key-type> <key>`. Include every host key the CRA offers
and check the fingerprints out of band before trusting them.

## Verify the installation

```bash
# CRDs registered
kubectl get crds | grep network-connector.sylvaproject.org

# Operator pod(s) running
kubectl get pods -A | grep network-operator
```

You should see the `network-connector.sylvaproject.org` CRDs (VRF, Network,
Destination, Layer2Attachment, Inbound, Outbound, PodNetwork, BGPPeering,
Collector, TrafficMirror, …) and a running operator deployment.

## Node readiness

During initialization nodes may be tainted until the network stack is ready. The
operator removes configured taints and sets a `NetworkOperatorReady` node
condition once health checks pass. See [Node Readiness](../reference/node-readiness.md)
for configuration and troubleshooting.

## Next steps

- [Concepts](concepts.md) — understand the model before you author resources.
- [Quick Start](quick-start.md) — a minimal end-to-end example.
