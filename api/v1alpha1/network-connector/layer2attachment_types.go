/*
Copyright 2022.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package networkconnector

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SRIOVConfig defines SR-IOV configuration for a Layer2Attachment.
// When enabled, the agent performs SR-IOV VF passthrough instead of
// creating VXLAN/VLAN interfaces via CRA. The CRA bridge and VXLAN
// setup is skipped entirely for SR-IOV attachments.
type SRIOVConfig struct {
	// Enabled controls whether SR-IOV is active. Immutable once set.
	Enabled bool `json:"enabled"`
}

// NodeIPConfig defines node IP assignment configuration for a Layer2Attachment.
type NodeIPConfig struct {
	// Enabled controls whether node IPs are assigned from the referenced Network.
	Enabled bool `json:"enabled"`

	// ReservedRanges lists IP ranges (CIDRs) within the Network that are reserved
	// for pod use and must not be allocated to nodes. Each entry must be a valid
	// CIDR that falls within the parent Network's address space.
	// +optional
	ReservedRanges []string `json:"reservedRanges,omitempty"`
}

// AnycastStatus holds anycast gateway information written by the controller.
type AnycastStatus struct {
	// MAC is the anycast gateway MAC address.
	MAC string `json:"mac"`

	// Gateways lists the anycast gateway addresses (IPv4 and/or IPv6).
	Gateways []string `json:"gateways,omitempty"`
}

// Layer2AttachmentSpec defines the desired state of Layer2Attachment.
// +kubebuilder:validation:XValidation:rule="self.networkRef == oldSelf.networkRef",message="networkRef is immutable"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.interfaceName) || self.interfaceName == oldSelf.interfaceName",message="interfaceName is immutable"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.sriov) || !has(self.sriov) || self.sriov.enabled == oldSelf.sriov.enabled",message="sriov.enabled is immutable"
type Layer2AttachmentSpec struct {
	// NetworkRef references a Network CRD by name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	NetworkRef string `json:"networkRef"`

	// Destinations selects Destination resources by label.
	// If omitted, no VRF plumbing is performed.
	// +optional
	Destinations *metav1.LabelSelector `json:"destinations,omitempty"`

	// NodeSelector selects which nodes receive this attachment.
	// +optional
	NodeSelector *metav1.LabelSelector `json:"nodeSelector,omitempty"`

	// InterfaceRef points to an existing host interface for non-HBN mode. The
	// referenced Network must have no VNI (non-HBN / pure L2).
	// When that Network carries a VLAN, the agent creates a VLAN sub-interface
	// on this NIC or bond (the parent stays declared out-of-band).
	// When the Network has neither VNI nor VLAN (native/untagged mode), the
	// per-node addresses and routes are placed directly on this interface;
	// native mode is supported only for physical ethernet NICs, not
	// bonds/bridges — address a bond/bridge via a VLAN sub-interface instead.
	// (A Network with a VNI but no VLAN is rejected: HBN requires both.)
	// On VMs the hypervisor provides the NIC.
	// If nil (HBN mode), a VXLAN interface is created automatically.
	// +optional
	InterfaceRef *string `json:"interfaceRef,omitempty"`

	// InterfaceName is the interface name suffix. Immutable once set.
	// +optional
	InterfaceName *string `json:"interfaceName,omitempty"`

	// MTU is the interface MTU.
	// +optional
	// +kubebuilder:validation:Minimum=1000
	// +kubebuilder:validation:Maximum=9000
	MTU *int32 `json:"mtu,omitempty"`

	// DisableAnycast disables the anycast gateway.
	// +optional
	DisableAnycast *bool `json:"disableAnycast,omitempty"`

	// DisableNeighborSuppression disables neighbor suppression.
	// +optional
	DisableNeighborSuppression *bool `json:"disableNeighborSuppression,omitempty"`

	// DisableSegmentation disables TX/RX segmentation offload on the interface.
	// +optional
	DisableSegmentation *bool `json:"disableSegmentation,omitempty"`

	// AcceptGratuitousARP makes the bridge accept gratuitous ARP on the nodes this
	// attachment selects, for setups that move a virtual IP by gratuitous ARP,
	// for example keepalived. When unset, the agent default applies: CRA-VSR
	// rejects gratuitous ARP, CRA-FRR accepts it, and NWOP_L2_ACCEPT_GARP on the
	// agent overrides both. Creating an attachment with true, changing it to
	// true, or changing nodeSelector while it is true requires membership in an
	// administrator group (operator flag --garp-admin-groups, default
	// system:masters). The referenced Network's VLAN and VNI are recorded when
	// the opt-in is approved, and the opt-in stays disabled while the Network is
	// missing or resolves to a different segment. Changing the referenced
	// Network's spec.vlan or spec.vni also requires an administrator group so
	// the opt-in cannot follow the Network to a different bridge.
	// +optional
	AcceptGratuitousARP *bool `json:"acceptGratuitousARP,omitempty"`

	// SRIOV is the SR-IOV configuration. When set, the CRA agent skips
	// VXLAN/VLAN bridge setup and configures VF passthrough instead.
	// +optional
	SRIOV *SRIOVConfig `json:"sriov,omitempty"`

	// NodeIPs is the node IP assignment configuration.
	// +optional
	NodeIPs *NodeIPConfig `json:"nodeIPs,omitempty"`
}

// Layer2AttachmentStatus defines the observed state of Layer2Attachment.
type Layer2AttachmentStatus struct {
	// ObservedGeneration is the most recent generation observed by the controller.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// InterfaceName is the interface name the agent creates for this attachment:
	// the spec.interfaceName override when set, otherwise the default
	// "vlan.<vlan>" derived from the referenced Network's VLAN. Empty when no
	// override is set and the Network (or its VLAN) cannot be resolved.
	// +optional
	InterfaceName string `json:"interfaceName,omitempty"`

	// NetworkIPv4 is the IPv4 CIDR of the referenced Network (spec.ipv4.cidr),
	// surfaced on the attachment for convenience. Empty when the Network has no
	// IPv4 pool or cannot be resolved.
	// +optional
	NetworkIPv4 string `json:"networkIPv4,omitempty"`

	// NetworkIPv6 is the IPv6 CIDR of the referenced Network (spec.ipv6.cidr).
	// Empty when the Network has no IPv6 pool or cannot be resolved.
	// +optional
	NetworkIPv6 string `json:"networkIPv6,omitempty"`

	// VRFs lists the VRF names this attachment is plumbed into, derived from the
	// matched Destinations (spec.destinations → Destination.spec.vrfRef). Sorted
	// and de-duplicated.
	// +optional
	VRFs []string `json:"vrfs,omitempty"`

	// SRIOVVlanID is the VLAN ID assigned for SR-IOV device traffic.
	// +optional
	SRIOVVlanID *int32 `json:"sriovVlanID,omitempty"`

	// Anycast holds anycast gateway information.
	// +optional
	Anycast *AnycastStatus `json:"anycast,omitempty"`

	// NodeAddresses holds per-node IP addresses allocated when nodeIPs.enabled is true.
	// Key is node name, value contains the allocated addresses.
	// +optional
	NodeAddresses map[string]AddressAllocation `json:"nodeAddresses,omitempty"`

	// Conditions represent the latest available observations of the resource's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// Layer2Attachment attaches a Network as a Layer 2 segment to a set of nodes.
// Supports HBN mode (VXLAN + VRF) and non-HBN mode (physical interface).
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=l2a
// +kubebuilder:printcolumn:name="NetworkRef",type=string,JSONPath=`.spec.networkRef`
// +kubebuilder:printcolumn:name="InterfaceName",type=string,JSONPath=`.status.interfaceName`
// +kubebuilder:printcolumn:name="IPv4",type=string,JSONPath=`.status.networkIPv4`
// +kubebuilder:printcolumn:name="IPv6",type=string,JSONPath=`.status.networkIPv6`,priority=10
// +kubebuilder:printcolumn:name="VRFs",type=string,JSONPath=`.status.vrfs`
// +kubebuilder:printcolumn:name="MTU",type=integer,JSONPath=`.spec.mtu`
// +kubebuilder:printcolumn:name="SRIOV",type=boolean,JSONPath=`.spec.sriov.enabled`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Layer2Attachment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Layer2AttachmentSpec   `json:"spec,omitempty"`
	Status Layer2AttachmentStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// Layer2AttachmentList contains a list of Layer2Attachment.
type Layer2AttachmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Layer2Attachment `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Layer2Attachment{}, &Layer2AttachmentList{})
}
