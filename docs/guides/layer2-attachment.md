---
title: Layer2Attachment
description: >-
  Attach a Network to a set of nodes as a Layer 2 segment — HBN mode (VXLAN +
  VRF overlay) or non-HBN mode (a plain VLAN sub-interface on a NIC/bond).
---

# Layer2Attachment

A `Layer2Attachment` (short name `l2a`) attaches a
[`Network`](../getting-started/concepts.md#foundation-vrf-and-network) to a set
of nodes as a Layer 2 segment. It is the resource that lands an L2 segment on
specific hosts — either as an automatically created VXLAN overlay plumbed into
VRFs (HBN mode) or as a plain VLAN sub-interface on an existing NIC or bond
(non-HBN mode).

You declare which `Network` to attach, which nodes receive it, and — for the
routed overlay — which `Destination`s bind it into VRFs. The operator derives
the per-node interface configuration and rolls it out via `NodeNetworkConfig`
and `NodeNetplanConfig`.

## How it works

There is no mode switch. Which data-plane mode you get is decided by **field
presence** — specifically whether `spec.interfaceRef` is set:

| | **HBN mode** | **non-HBN mode** (pure L2) |
|---|---|---|
| `interfaceRef` | **omitted** | **set** (name of a NIC/bond) |
| Interface created | VXLAN interface (automatic) | VLAN sub-interface on that NIC/bond |
| `Network` `vni` | **required** | must **not** be set |
| `destinations` | set → plumbed into VRFs | typically omitted → pure L2 bridge |
| Data plane | VXLAN tunnel + VRF overlay (BGP-EVPN) | plain VLAN sub-interface |
| Applied by | CRA agents (`NodeNetworkConfig`) | netplan / hbn-l2 agent (`NodeNetplanConfig`) |

The two levers are:

- **`interfaceRef`** — the HBN/non-HBN toggle. Nil means "create a VXLAN"; a
  value means "create a VLAN sub-interface on that named interface".
- **`vni` on the referenced `Network`** — required for HBN (the VXLAN needs a
  VNI), must be absent for non-HBN (pure L2 has no overlay).

`destinations` is an independent, orthogonal choice: it plumbs the segment into
VRFs. It is usual in HBN mode and usually omitted in non-HBN mode, but the mode
itself is decided only by `interfaceRef`.

!!! note "Mode is decided by field presence"
    See
    [Deployment modes: HBN vs. non-HBN (pure L2 / netplan)](../getting-started/concepts.md#deployment-modes-hbn-vs-non-hbn-pure-l2-netplan)
    for the full model, including how the L3 overlay (`NodeNetworkConfig` → CRA
    agents) and host L2 plumbing (`NodeNetplanConfig` → netplan/hbn-l2 agent)
    are split in *both* modes.

## Prerequisites

Before creating a `Layer2Attachment` you need:

- A **`Network`** referenced by `spec.networkRef`, in the same namespace.
    - For **HBN mode**, the `Network` must carry a `vni` (and typically a
      `vlan`).
    - For **non-HBN mode**, the `Network` must **not** carry a `vni` — it is a
      pure L2 segment.
- For **HBN mode** with routing: one or more **`Destination`** CRDs carrying
  labels your `spec.destinations` selector matches, each bound to a **VRF** via
  `vrfRef`.
- **Nodes labeled** so your `spec.nodeSelector` can select the hosts that should
  receive the attachment.
- For **non-HBN mode**: the interface named in `spec.interfaceRef` (for example
  `bond0`) must already exist on every selected node.

## HBN mode (VXLAN + VRF)

Omit `interfaceRef`. A VXLAN interface is created automatically, and
`destinations` plumb the segment into one or more VRFs. The referenced `Network`
must have a `vni`.

```yaml
apiVersion: network-connector.sylvaproject.org/v1alpha1
kind: Layer2Attachment
metadata:
  name: l2a-vlan501
  namespace: default
spec:
  networkRef: "net-vlan501"
  destinations:
    matchLabels:
      type: gateway
```

This references a `Network` `net-vlan501` (which has `vlan: 501` and
`vni: 4000002`) and selects every `Destination` labeled `type: gateway`. Those
Destinations resolve to a VRF via `vrfRef`, so the segment is imported into that
VRF as a VXLAN + VRF overlay. The resulting VRF names appear in
`status.vrfs`.

### Multiple attachments in the same VRF

Attaching several VLANs to the **same** VRF is just several `Layer2Attachment`s
that select the same `Destination` label. Here VLAN 501 and VLAN 502 both land
in the `type: gateway` VRF:

```yaml
apiVersion: network-connector.sylvaproject.org/v1alpha1
kind: Layer2Attachment
metadata:
  name: l2a-l3-vlan501
spec:
  networkRef: "net-vlan501"
  destinations:
    matchLabels:
      type: gateway
---
apiVersion: network-connector.sylvaproject.org/v1alpha1
kind: Layer2Attachment
metadata:
  name: l2a-l3-vlan502
spec:
  networkRef: "net-vlan502"
  destinations:
    matchLabels:
      type: gateway
```

### One attachment in multiple VRFs

When a `destinations` selector matches Destinations in multiple VRFs, the
operator places the attachment's IRB in a deterministic local combo VRF. The
combo VRF routes each selected Destination prefix through its Fabric VRF, and
each Fabric VRF routes the attached Network back through the combo VRF for EVPN
export. Because the L2 segment is directly attached to the combo VRF, this does
not require source-based policy routes in the cluster VRF.

Static next-hop VRF routes do not require BGP VRF imports. The CRA-VSR agent
only configures a combo VRF's BGP import route map when `vrfImports` are
present; static-only combo VRFs have no BGP import route-map reference.

Multi-VRF attachments require HBN mode with the anycast gateway enabled. A
pure-L2 Network or `disableAnycast: true` cannot attach the segment to the combo
VRF and is therefore rejected. A `listenRange` BGPPeering referencing a
multi-VRF attachment terminates in the combo VRF; accepted routes are imported
into every selected Fabric VRF for EVPN export.

!!! tip "Anycast gateway"
    In HBN mode the operator provisions an anycast gateway for the segment; its
    MAC and gateway addresses are surfaced in `status.anycast`. Disable it with
    `spec.disableAnycast: true` when the gateway lives elsewhere.

## non-HBN mode (pure L2 / VLAN sub-interface)

Set `interfaceRef` to the name of an existing NIC or bond. The agent creates a
**VLAN sub-interface** on it — a plain L2 segment with no overlay. Omit
`destinations` for a pure L2 bridge with no VRF plumbing. The referenced
`Network` must **not** have a `vni`.

```yaml
# Network for a pure-L2 segment: vlan only, NO vni
apiVersion: network-connector.sylvaproject.org/v1alpha1
kind: Network
metadata:
  name: net-vlan700
spec:
  vlan: 700
---
# non-HBN: VLAN sub-interface on an existing bond, no VRF plumbing
apiVersion: network-connector.sylvaproject.org/v1alpha1
kind: Layer2Attachment
metadata:
  name: l2a-vlan700
spec:
  networkRef: "net-vlan700"
  interfaceRef: "bond0"
  nodeSelector:
    matchLabels:
      node-role.kubernetes.io/worker: ""
```

Because `interfaceRef` is set, the agent creates `bond0.700` — a VLAN
sub-interface on `bond0` — on every node matched by the `nodeSelector`. Because
`destinations` is omitted, there is no VRF plumbing: a pure L2 bridge only. The
`Network` carries only a `vlan` and no `vni`, as required in this mode.

!!! warning "The interface must exist on the node"
    `bond0` (or whichever interface you name) must already exist on each
    selected node. If it does not, the attachment reports the
    `InterfaceNotFound` condition. On VMs the hypervisor provides the NIC; on
    bare metal it is a physical NIC or bond.

### Native / untagged mode (address the interface directly)

If the referenced `Network` has **no `vlan`** (and no `vni`), no VLAN
sub-interface is created: the per-node addresses and routes are placed
**directly on `interfaceRef`**. This suits handing a whole physical NIC to a
workload — e.g. a VMware vNIC — without tagging.

!!! warning "Native mode is ethernet-only"
    Native/untagged addressing is written under netplan `ethernets:`, so
    `interfaceRef` must be a **physical ethernet NIC**. A bond or bridge cannot
    be addressed this way — netplan would reject redefining it under
    `ethernets:`. To put a segment on a bond/bridge, give the `Network` a `vlan`
    and use the VLAN sub-interface (the bond/bridge stays declared out-of-band).

The parent interface is **not** synthesized by the operator: for a tagged VLAN
the parent (`eth1`/`bond0`) must already be declared out-of-band — via host
netplan for a physical NIC, or an `InterfaceConfig` for a bond/bridge — the same
way the HBN trunk is declared in a static `10-hbn.yaml`.

## Field reference

Key `spec` fields — see the
[CRD Reference](../reference/crd-reference.md#layer2attachment) for the complete,
authoritative list.

| Field | Type | Notes |
|---|---|---|
| `networkRef` | string | **Required, immutable.** Name of the `Network` to attach. |
| `destinations` | label selector | Selects `Destination`s by label. Omitted → no VRF plumbing. |
| `nodeSelector` | label selector | Which nodes receive the attachment. |
| `interfaceRef` | string | Nil → HBN VXLAN. Set → VLAN sub-interface on that NIC/bond (non-HBN). The mode toggle. |
| `interfaceName` | string | **Immutable.** Interface name suffix. Defaults to `vlan.<vlan>`. |
| `mtu` | int32 | Interface MTU, `1000`–`9000`. |
| `disableAnycast` | bool | Disable the anycast gateway. |
| `disableNeighborSuppression` | bool | Disable neighbor suppression. |
| `disableSegmentation` | bool | Disable TX/RX segmentation offload on the interface. |
| `acceptGratuitousARP` | bool | Accept gratuitous ARP on the bridge. Unset: agent default, see below. |
| `sriov.enabled` | bool | **Immutable.** SR-IOV VF passthrough; skips VXLAN/VLAN bridge setup. |
| `nodeIPs.enabled` | bool | Assign per-node IPs from the referenced `Network`. |
| `nodeIPs.reservedRanges` | []CIDR | Ranges within the Network reserved for pods, never allocated to nodes. |

!!! warning "Immutable fields"
    `networkRef`, `interfaceName` and `sriov.enabled` are immutable — the
    tunnels and allocations derived from them cannot be rebound in place. To
    change them, delete and recreate the resource.

## Common tasks

### Set the MTU

```yaml
spec:
  networkRef: "net-vlan501"
  mtu: 9000
```

`mtu` accepts values from `1000` to `9000`.

### Target specific nodes

Use `nodeSelector` to land the segment only on the intended hosts:

```yaml
spec:
  networkRef: "net-vlan501"
  nodeSelector:
    matchLabels:
      node-role.kubernetes.io/worker: ""
```

An L2 segment must land on specific nodes; without a `nodeSelector` the
attachment's node scope follows the operator's defaults.

### Assign node IPs

Allocate per-node addresses from the referenced `Network`, reserving part of the
range for pod use:

```yaml
spec:
  networkRef: "net-vlan501"
  destinations:
    matchLabels:
      type: gateway
  nodeIPs:
    enabled: true
    reservedRanges:
      - "10.250.40.0/26"
```

Each `reservedRanges` entry must be a valid CIDR that falls within the parent
`Network`'s address space; those addresses are never allocated to nodes. The
resulting per-node addresses appear in `status.nodeAddresses`.

### SR-IOV passthrough

Enable SR-IOV to perform VF passthrough instead of creating a VXLAN/VLAN bridge:

```yaml
spec:
  networkRef: "net-vlan501"
  sriov:
    enabled: true
```

!!! warning "SR-IOV skips bridge setup and is immutable"
    When `sriov.enabled` is `true` the agent skips VXLAN/VLAN bridge setup
    entirely and configures VF passthrough. `sriov.enabled` is immutable — to
    turn it on or off, delete and recreate the attachment.

### Disable anycast, neighbor suppression, or segmentation

Independent booleans tune the interface behaviour:

```yaml
spec:
  networkRef: "net-vlan501"
  disableAnycast: true
  disableNeighborSuppression: true
  disableSegmentation: true
```

- `disableAnycast` — do not provision the anycast gateway (use when the gateway
  lives elsewhere).
- `disableNeighborSuppression` — turn off ARP/ND suppression on the segment.
- `disableSegmentation` — turn off TX/RX segmentation offload on the interface.
- `acceptGratuitousARP` — accept gratuitous ARP on the bridge, see below. The
  setting belongs to the attachment, so it applies on the nodes that this
  `Layer2Attachment` selects.

!!! warning "CRA-VSR rejects gratuitous ARP by default"
    On CRA-VSR nodes the bridge of a Layer 2 network ignores gratuitous ARP, so a
    workload cannot announce another address of the network. CRA-FRR nodes keep
    accepting it. Whether a bridge accepts gratuitous ARP is decided in this order:

    1. `acceptGratuitousARP: true` on the network: accept.
    2. `NWOP_L2_ACCEPT_GARP` on the agent DaemonSet: `always` accepts and `never`
       rejects on every bridge of the node. Other values are ignored with a warning.
    3. The agent default: CRA-VSR rejects, CRA-FRR accepts.

    Setups that move a virtual IP by gratuitous ARP, for example keepalived, need
    `acceptGratuitousARP: true` on CRA-VSR. Because it changes the bridge policy
    for every user of the segment, creating an attachment with
    `acceptGratuitousARP: true`, changing it to `true`, or changing
    `spec.nodeSelector` while it stays `true` is rejected unless the request
    comes from a member of an administrator group configured with the operator
    flag `--garp-admin-groups` (default `system:masters`). Ordinary
    `Layer2Attachment` write permissions alone are not enough; removing the
    opt-in or updating unrelated fields does not require the admin group.
    The workload operator records the referenced `Network`'s VLAN and VNI when
    the opt-in is approved (on create, on enabling `acceptGratuitousARP`, or on
    a `nodeSelector` change while it stays enabled). The intent builder enables
    the opt-in only while the resolved `Network` has the same VLAN and VNI. If
    the `Network` did not exist when the attachment was approved, or if its
    VLAN/VNI later changed, the opt-in stays disabled. To approve the current
    segment, an administrator can change `spec.nodeSelector` or toggle
    `acceptGratuitousARP` off and on.

    Changing `spec.vlan` or `spec.vni` on a `Network` requires membership in an
    administrator group on workload clusters (validating webhook) and on the
    management cluster (`config/management` policy), so an approved opt-in
    cannot move to a different bridge. This Network edit restriction applies
    even when no attachment opts in.

    !!! warning "API authorization change also applies to CRA-FRR"
        The administrator-group checks for `Layer2Attachment` /
        `Layer2NetworkConfiguration` opt-in changes and for `Network`
        `spec.vlan`/`spec.vni` changes are API authorization changes separate
        from the CRA-VSR runtime default. They also affect CRA-FRR clusters,
        even when no attachment opts in, and can break existing editors or
        provisioning automation. Before upgrading:

        - add the groups of everyone and everything that edits these fields to
          the workload operator flag `--garp-admin-groups` (comma-separated,
          default `system:masters`);
        - update the literal `'system:masters'` group expressions in
          `config/management/garp_validation_policy.yaml` to the same group
          list before applying the management bundle;
        - include the `network-sync` client identity on workload clusters
          (its CAPI kubeconfig is normally cluster-admin, i.e.
          `system:masters`; otherwise include its group in
          `--garp-admin-groups`).

        Without this, Network VLAN/VNI edits by non-`system:masters` users and
        opt-in changes are denied after the upgrade, including on CRA-FRR.

    On a management cluster that syncs intent to workload clusters, the
    workload operator only sees the `network-sync` client, not the author of the
    change. Install `config/management` (including its
    `ValidatingAdmissionPolicy`, Kubernetes 1.30+) so the group checks for the
    attachment opt-in and for Network `spec.vlan`/`spec.vni` changes run on
    the management cluster against the author's groups; configure the policy's
    group list to match the workload operator's `--garp-admin-groups` before
    upgrading. The workload operator still requires the `network-sync` client
    identity to be an administrator there.
    The CRA-VSR default changes when the
    new agent DaemonSet rolls out, not through a `NetworkConfigRevision` canary.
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

## Verify

List your attachments — the short name is `l2a`, and the printer columns show
the referenced Network, interface name, VRFs, MTU, SR-IOV and readiness:

```bash
kubectl get l2a
kubectl get layer2attachment l2a-vlan501 -o wide
```

Inspect what was derived via `status`:

```bash
# Interface the agent creates (spec.interfaceName override or "vlan.<vlan>")
kubectl get l2a l2a-vlan501 -o jsonpath='{.status.interfaceName}'

# VRFs the segment was plumbed into (HBN mode; empty in non-HBN)
kubectl get l2a l2a-vlan501 -o jsonpath='{.status.vrfs}' | jq

# Anycast gateway MAC and addresses (HBN mode)
kubectl get l2a l2a-vlan501 -o jsonpath='{.status.anycast}' | jq
```

Check the conditions:

```bash
kubectl get l2a l2a-vlan501 -o jsonpath='{.status.conditions}' | jq
```

A healthy attachment reports `Ready=True`. The `InterfaceNotFound` condition
signals that a referenced interface is missing on a node. See
[Status and conditions](../getting-started/concepts.md#status-and-conditions).

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `InterfaceNotFound` condition | `spec.interfaceRef` names a NIC/bond that does not exist on a selected node. | Correct `interfaceRef`, or ensure the interface exists on every matched node. |
| Attachment lands on the wrong hosts / no hosts | `spec.nodeSelector` matches the wrong nodes or none. | Fix the selector labels; label the intended nodes. |
| HBN: `status.vrfs` empty | `spec.destinations` matched no `Destination`, or the matched Destination has no `vrfRef`. | Check the selector labels and the Destination's `vrfRef`. |
| VXLAN not created in HBN mode | The referenced `Network` has no `vni`. | Add a `vni` to the `Network` (HBN requires it). |
| non-HBN attachment rejected / misbehaving | The referenced `Network` carries a `vni`, but pure L2 must not. | Use a `Network` without a `vni` for non-HBN mode. |
| Change to `networkRef`, `interfaceName` or `sriov.enabled` rejected | These fields are **immutable**. | Delete and recreate the attachment. |
| Attachment stuck `Terminating` | Another resource (for example a `BGPPeering` via `attachmentRef`) still references it. | Delete the referencing resource first; see the [deletion order](../getting-started/concepts.md#lifecycle-and-deletion-order). |

## Related

- [Inbound](inbound.md) — allocate ingress LoadBalancer IPs from a Network.
- [BGPPeering](bgp-peering.md) — listenRange mode opens a BGP listen-range on an
  L2 segment via `attachmentRef`.
- [Traffic Mirroring](traffic-mirroring.md) — a `Layer2Attachment` can be a
  mirror source.
- [CRD Reference](../reference/crd-reference.md#layer2attachment) — every field
  and constraint.
