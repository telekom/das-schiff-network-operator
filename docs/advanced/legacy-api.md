---
title: Legacy API
description: >-
  The low-level network.t-caas.telekom.com CRDs for advanced users who author
  VRF, Layer 2 and mirroring config directly instead of via intent.
---

# Legacy API (network.t-caas.telekom.com)

The `network.t-caas.telekom.com/v1alpha1` API group is the original, low-level
interface to the network operator. Its resources map almost directly onto FRR,
VXLAN and host-interface concepts, so they are powerful but verbose and easy to
misconfigure.

!!! warning "Use the intent API for new deployments"
    New deployments should use the intent API in the
    `network-connector.sylvaproject.org` group — see
    [Concepts](../getting-started/concepts.md) and the
    [Inbound guide](../guides/inbound.md). Intent resources are the recommended,
    user-facing API. The low-level resources on this page remain **supported** as
    a direct-use escape hatch for existing and advanced setups, but you have to
    manage VNIs, route targets and node selection yourself.

All resources below are **cluster-scoped**.

Node selectors are re-evaluated when a ready node's labels change. The operator
rebuilds that node's `NodeNetworkConfig` and `NodeNetplanConfig`, adding or removing
selected networks and VRFs without creating a new global `NetworkConfigRevision`.
The operator hashes the resolved node network and Netplan specifications in
`NodeNetworkConfig.spec.configHash`, excluding labels and revision metadata.
Each reconciliation loads the operator's VRF configuration once and builds all
ready nodes from that snapshot.
Agents track `status.lastAppliedConfigHash` alongside the global revision.
Unrelated labels, or selector changes that produce identical configuration, do
not trigger deployment. A new global revision with identical node configuration
updates provenance without reapplying it. Label-driven configuration changes use
the same rollout concurrency limit as revision changes.
Failed node-local updates do not invalidate the global revision, so correcting
the node labels can recover the configuration. Deployment timeouts are measured
using `spec.configUpdateTime` and agent status updates; timed-out node-local
updates do not permanently occupy rollout slots.
Changing either the resolved configuration hash or the global revision starts
a fresh acknowledgement timeout, including revision-only provenance updates.

### Revision deployment and node recovery

`NetworkConfigRevision.status.deployed` is a persistent marker set after the
first complete rollout: every registered node, including NotReady nodes, must
have successfully acknowledged the revision and its current resolved
configuration at least once,
and no ready node may still need a configuration update. An empty cluster does
not count as a completed rollout.

Each agent persists `NodeNetworkConfig.status.lastSuccessfulRevision` and
`lastSuccessfulConfigHash` when provisioning succeeds. Subsequent provisioning
or failed recovery attempts preserve that success history. A node whose desired
revision and config hash match this history stays rollout-complete, even if it
reboots while other nodes are still being deployed. Its recovery is excluded
from rollout failure and concurrency accounting immediately, not only after a
timeout. `ncr.status.ready` counts these successful deployments, not current
node health; `status.total` includes all registered nodes.

A first attempt without matching success history still uses the normal failure
and timeout rules during the initial rollout, even while the node is NotReady.
Success with another revision or hash does not exempt the new attempt.
Once `deployed` is true, later failures remain node-local: they do not set
`isInvalid` or trigger cluster-wide rollback. Node configuration status and
errors remain visible, and timed-out recovery attempts release their rollout
slots so other nodes can progress. New revisions must complete their own rollout
before receiving this protection.

Agents still reapply configuration after a reboot when their local saved config
is absent; in particular, a rebooted vSR still needs configuration. The deployment
marker does not bypass agent provisioning or health checks.
An invalid first attempt is still skipped until the revision or resolved
configuration hash changes, but failed recovery of a previously successful
configuration can be retried. A new revision with the same hash must still be
attempted if no local applied configuration remains.
CRA agents watch config creation, recreation, and spec changes, not their own
status-only updates, so repeated recovery failures follow controller error
backoff instead of immediately triggering another attempt.
An upgraded agent preserves the last provisioned acknowledgement into success
history before changing its status to provisioning, even if the spec already
targets another revision. A failed attempt alone
(`lastAppliedRevision` / `lastAppliedConfigHash`) is never success evidence.
Deploy the updated CRDs before agents so the API server retains the new fields;
older agents do not persist this per-node history.

On upgrade, the operator also recognizes previously completed rollouts from
persisted counters (`ready == total > 0`, no ongoing or queued work), provided
every currently registered node has a retained NNC owned by that Node's UID.
Matching node names or counts alone is insufficient: deleted or replaced nodes'
configs do not contribute to completion evidence or rollout counters. A
same-name replacement receives a fresh NNC without the old node's success or
node-local protection; rebooting an existing Node retains its UID and history.
Already-invalid revisions are not automatically
rehabilitated. Any non-empty acknowledgement on these retained NNCs
must match the candidate revision, even if the NNC spec has advanced to another
revision. Non-empty successful history must also name the candidate: a failed
attempt acknowledging the candidate cannot override success on another revision.
An empty acknowledgement on the candidate spec also blocks backfill;
an unchanged config hash alone is not proof of a complete rollout of a new
revision.

## VRFRouteConfiguration

Defines a VRF and the routes leaked between it and the cluster VRF. Multiple
`VRFRouteConfiguration` objects may target the **same** `vrf`; they are merged by
`seq` at revision-build time.

| Field | Type | Notes |
|-------|------|-------|
| `vrf` | string | VRF name. Max length 12. |
| `routeTarget` | string | Route target for the VRF. |
| `vni` | int | VXLAN VNI for the VRF. |
| `import` | list | Prefix items leaked from this VRF into the cluster VRF (required). |
| `export` | list | Prefix items leaked from the cluster VRF into this VRF (required). |
| `aggregate` | list of string | Aggregate routes to announce. |
| `sbrPrefixes` | list of string | Traffic from these prefixes is sent straight to this VRF (source-based routing). |
| `seq` | int | **Required.** Sequence of the generated route-map (1–65534). |
| `communities` | list of string | Communities set on export. Replaces the deprecated `community`. |
| `nodeSelector` | label selector | Nodes to create the VRF on. |
| `loopbacks` | list | Per-node loopbacks; each has `name` and a `subnet` from which a per-node IP is allocated. |

Each entry in `import` / `export` is a prefix item with `cidr`, `action`
(`permit` or `deny`), an optional `seq`, and optional `ge` / `le` prefix-length
bounds.

Blackholes generated by `aggregate` are last-resort routes: ordinary routes to
the same prefix take precedence, while the blackhole remains a fallback when
no preferred route exists. Other blackhole routes retain their normal preference.
The generated `NodeNetworkConfig` marks these routes with `lastResort: true`;
each CRA agent translates that intent into its native route preference.
Longest-prefix matching is unchanged.
Upgrading regenerates legacy configurations containing aggregates even when
their inputs are unchanged, using the normal revision rollout.

```yaml
apiVersion: network.t-caas.telekom.com/v1alpha1
kind: VRFRouteConfiguration
metadata:
  name: example-vrf
spec:
  vrf: example
  vni: 100100
  routeTarget: "64512:100100"
  seq: 10
  import:
    - cidr: 10.0.0.0/8
      action: permit
  export:
    - cidr: 192.168.10.0/24
      action: permit
      le: 32
  communities:
    - "64512:100"
  nodeSelector:
    matchLabels:
      node-role.kubernetes.io/worker: ""
```

!!! note
    `seq` is required. It orders the generated route-map; the maximum is 65534
    because an explicit default-deny is sometimes appended.

## Layer2NetworkConfiguration

Defines a Layer 2 (VLAN/VXLAN) segment and, optionally, its integrated routing
and bridging into a VRF.

| Field | Type | Notes |
|-------|------|-------|
| `id` | int | **Required.** VLAN ID of the Layer 2 network. |
| `mtu` | int | **Required.** Interface MTU (1000–9000). |
| `vni` | int | **Required.** VXLAN VNI (1–16777215). |
| `anycastMac` | string | Anycast gateway MAC address (if anycast is desired). |
| `anycastGateways` | list of string | Anycast gateways to configure on the bridge. |
| `advertiseNeighbors` | bool | Advertise host routes for local neighbors. |
| `createMacVLANInterface` | bool | Create a MACVLAN attach interface. |
| `neighSuppression` | bool | Enable ARP / ND suppression. |
| `acceptGratuitousARP` | bool | Accept gratuitous ARP on the bridge. Requires an administrator group (see below); unset: agent default. |
| `vrf` | string | VRF to attach the Layer 2 network to (default VRF if unset). |
| `nodeSelector` | label selector | Nodes to create the Layer 2 network on. |

```yaml
apiVersion: network.t-caas.telekom.com/v1alpha1
kind: Layer2NetworkConfiguration
metadata:
  name: example-l2
spec:
  id: 100
  mtu: 9000
  vni: 100200
  anycastMac: "02:00:00:00:00:01"
  anycastGateways:
    - 192.168.100.1/24
  neighSuppression: true
  vrf: example
  nodeSelector:
    matchLabels:
      node-role.kubernetes.io/worker: ""
```

!!! warning "CRA-VSR rejects gratuitous ARP by default"
    On CRA-VSR nodes the bridge of a Layer 2 network ignores gratuitous ARP, so a
    workload cannot announce another address of the network. CRA-FRR nodes keep
    accepting it. Whether a bridge accepts gratuitous ARP is decided in this order:

    1. `acceptGratuitousARP: true` on the network: accept.
    2. `NWOP_L2_ACCEPT_GARP` on the agent DaemonSet: `always` accepts and `never`
       rejects on every bridge of the node. Other values are ignored with a warning.
    3. The agent default: CRA-VSR rejects, CRA-FRR accepts.

    Setups that move a virtual IP by gratuitous ARP, for example keepalived, need
    `acceptGratuitousARP: true` on CRA-VSR. On the legacy API, enabling
    `acceptGratuitousARP`, changing `nodeSelector` while it stays enabled, or
    changing `id`/`vni` while it stays enabled requires membership in an
    administrator group configured with the operator flag `--garp-admin-groups`
    (default `system:masters`). The shipped
    `layer2networkconfiguration-editor-role` alone is not sufficient.

    !!! warning "API authorization change also applies to CRA-FRR"
        These administrator-group checks are API authorization changes separate
        from the CRA-VSR runtime default, so they also apply on CRA-FRR clusters.
        On the intent API, changing a `Network`'s `spec.vlan` or `spec.vni`
        requires the same group membership even when no attachment opts in.
        Before upgrading, add existing editor and provisioning-automation groups
        to `--garp-admin-groups` (and update the literal `'system:masters'`
        expressions in `config/management/garp_validation_policy.yaml` on
        management clusters; see the [Layer2Attachment guide](../guides/layer2-attachment.md)).
        Otherwise those updates are denied after the upgrade. The
        CRA-VSR default changes when the new agent DaemonSet rolls out, not
        through a `NetworkConfigRevision` canary.
    When the agent starts with another gratuitous ARP policy (first start of
    this release, or a changed `NWOP_L2_ACCEPT_GARP`), it applies its unchanged
    `NodeNetworkConfig` once more, so existing bridges take the new setting
    without a network change. On CRA-FRR, upgrade the CRA before the agent: an
    older CRA ignores the setting without an error. If the agent came first,
    restart its pod after the CRA upgrade to apply the configuration again.

    If applying or the health check after it fails, the agent restores the last
    configuration that worked, with the gratuitous ARP policy it was applied with.
    Both are in the file that `--nodenetworkconfig-path` names. The shipped
    DaemonSets keep this file inside the container, so it is gone after a pod or
    container restart, also after a changed `NWOP_L2_ACCEPT_GARP`. Until the new
    agent has applied a configuration once, it has nothing to restore: the node
    keeps what the failed attempt left, and the agent reports the error and tries
    again if the configuration worked on this node before. To accept
    gratuitous ARP again as before this release, set `NWOP_L2_ACCEPT_GARP=always`,
    also if the variable was unset then. Put the file on a `hostPath` to restore
    across restarts.

    On CRA-FRR, rejecting needs `net.ipv4.conf.all.arp_accept=0` in the network
    namespace of the CRA, which is the kernel default. The kernel uses the larger
    of the global and the bridge value, so with another global value the kernel
    still accepts gratuitous ARP on every bridge. The CRA does not check this.

    Limit on CRA-FRR: rejecting covers only gratuitous ARP, where the sender and
    target address are the same. Neighbour sync still learns from an unsolicited
    ARP reply with a different target address and creates an entry for it,
    because nodes with anycast gateways receive replies to other nodes' requests.
    That is looser than the kernel with `arp_accept=0`.

    Neighbour sync also reads the policy and the neighbour table before it writes
    an entry, and the kernel has no "update only" request. So one gratuitous ARP
    can still leave an entry on a rejecting bridge if it arrives in the moment in
    which the entry of that address expires, or in which the policy changes to
    reject. From then on it is an existing entry: it stays while its sender
    answers, and later gratuitous ARP can update it.

    Rejecting also only stops new entries: gratuitous ARP still changes the MAC
    address of an entry that exists, so it does not stop a workload from taking
    over an address that is already in use.

## Legacy traffic mirroring (MirrorTarget + MirrorSelector)

Legacy mirroring is expressed as a pair: a **`MirrorTarget`** describes where
mirrored traffic goes (a remote GRE-encapsulated collector), and a
**`MirrorSelector`** describes what traffic to capture and from which source.

!!! note "Superseded by intent-based mirroring"
    The intent-based [Traffic Mirroring](../guides/traffic-mirroring.md)
    (`Collector` + `TrafficMirror` in the `network-connector.sylvaproject.org`
    group) supersedes `MirrorTarget` / `MirrorSelector`. Prefer it for new
    configurations.

**MirrorTarget** (short name `mirrortarget`):

| Field | Type | Notes |
|-------|------|-------|
| `type` | string | **Required.** GRE encapsulation type: `l2gre` or `l3gre`. |
| `destinationIP` | string | **Required.** Remote collector IP the tunnel points to. |
| `key` | int | Optional GRE encapsulation key. |
| `destinationVrf` | string | **Required.** VRF the GRE tunnel lives in (a user-created `VRFRouteConfiguration` with VNI + route target). Max length 12. |
| `sourceLoopback` | string | **Required.** Name of the loopback (defined on the destination VRF) whose per-node IP is the tunnel source. |

**MirrorSelector** (short name `mirrorselector`):

| Field | Type | Notes |
|-------|------|-------|
| `trafficMatch` | object | Which packets to mirror. Empty matches all traffic on the source. |
| `mirrorTarget` | object reference | **Required.** References the `MirrorTarget` (collector). |
| `mirrorSource` | object reference | **Required.** References the `Layer2NetworkConfiguration` or `VRFRouteConfiguration` whose traffic is captured. |
| `direction` | string | **Required.** Direction to mirror: `ingress` or `egress`. |

```yaml
apiVersion: network.t-caas.telekom.com/v1alpha1
kind: MirrorTarget
metadata:
  name: example-collector
spec:
  type: l3gre
  destinationIP: 203.0.113.10
  destinationVrf: example
  sourceLoopback: lo.mir
---
apiVersion: network.t-caas.telekom.com/v1alpha1
kind: MirrorSelector
metadata:
  name: example-mirror
spec:
  direction: ingress
  mirrorTarget:
    kind: MirrorTarget
    name: example-collector
  mirrorSource:
    kind: Layer2NetworkConfiguration
    name: example-l2
```

The `sourceLoopback` must reference a loopback defined under `loopbacks` on the
destination VRF's `VRFRouteConfiguration`; the operator allocates a per-node IP
from that loopback's subnet for the GRE tunnel source.

## Operator-internal resources

The following resources also live in `network.t-caas.telekom.com/v1alpha1` but
are **generated by the operator** — do not author them directly:

- **`BGPPeering`** (this group's variant) — legacy BGP peering config resolved
  into the revision.
- **`NodeNetworkConfig`** (`nnc`) — resolved per-node FRR/VXLAN/VRF/BGP config.
- **`NodeNetplanConfig`** — desired per-node host interface state.
- **`NetworkConfigRevision`** (`ncr`) — cluster-wide config snapshot and rollout
  status.

These are read-only from a user's perspective. For how to inspect them when
debugging, see [Debugging](debugging.md).

## Related

- [Debugging](debugging.md) — inspecting the generated per-node resources.
- [Traffic Mirroring](../guides/traffic-mirroring.md) — the intent-based
  replacement for `MirrorTarget` / `MirrorSelector`.
- [Concepts](../getting-started/concepts.md) and the
  [Inbound guide](../guides/inbound.md) — the recommended intent API.
- [CRD Reference](../reference/crd-reference.md) — full field reference.
