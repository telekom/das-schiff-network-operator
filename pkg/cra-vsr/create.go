/*
Copyright 2025.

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

package cra

import (
	"fmt"
	"net"
	"os"
	"slices"
	"strings"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/types"
)

const (
	hwAddrByteSize = 6
)

var macPrefix = []byte("\x02\x54")

func isIPv4(addr string) bool {
	parsedIP, _, err := net.ParseCIDR(addr)
	if err != nil {
		parsedIP = net.ParseIP(addr)
		if parsedIP == nil {
			return false
		}
	}

	return parsedIP.To4() != nil
}

func getIPvX(addr string) IPvX {
	if isIPv4(addr) {
		return IPv4
	}

	return IPv6
}

func generateMAC(ip net.IP) (string, error) {
	if ip.To4() == nil {
		return "", fmt.Errorf("generateMAC is only working with IPv4 addresses")
	}
	hwaddr := make([]byte, hwAddrByteSize)
	copy(hwaddr, macPrefix)
	copy(hwaddr[2:], ip.To4())

	return net.HardwareAddr(hwaddr).String(), nil
}

func (m *Manager) generateUnderlayMAC() string {
	macAddr, _ := generateMAC(net.ParseIP(m.baseConfig.VTEPLoopbackIP))
	return macAddr
}

func (Manager) createIPAddress(addr string, ipv4, ipv6 *IPAddressList) {
	ipList := ipv6
	if isIPv4(addr) {
		ipList = ipv4
	}
	ipList.IPAddresses = append(ipList.IPAddresses, IPAddress{
		IP: addr,
	})
}

func (Manager) createVRF(name string, table int, ns *Namespace) *VRF {
	ns.VRFs = append(ns.VRFs, VRF{
		Name:       name,
		TableID:    table,
		Interfaces: &Interfaces{},
		Routing: &Routing{
			NCOperation: Replace,
			Static:      &StaticRouting{},
			BGP:         &BGP{},
		},
	})
	return &ns.VRFs[len(ns.VRFs)-1]
}

func (m *Manager) createBridge(
	name string, macAddr string, intfs *Interfaces,
	mtu int, underlayRMAC, assignEUI bool,
) *Bridge {
	br := Bridge{
		Name: name,
		MTU:  &mtu,
	}

	if macAddr == "" && underlayRMAC {
		macAddr = m.generateUnderlayMAC()
	}
	if macAddr != "" {
		br.Ethernet = &Ethernet{
			MacAddress: macAddr,
		}
	}
	if !assignEUI {
		br.NetworkStack = &NetworkStack{
			IPv6: &NetworkStackV6{
				AddrGenMode: types.ToPtr(NoLinkLocal),
			},
		}
	}

	intfs.Bridges = append(intfs.Bridges, br)

	return &intfs.Bridges[len(intfs.Bridges)-1]
}

// sendRedirectsEnv is the transitional opt-out of disableSendRedirects.
const sendRedirectsEnv = "NWOP_SEND_REDIRECTS"

// sendRedirectsPolicyVersion names the send-redirects rendering. Change it when
// the rendering of an unchanged NodeNetworkConfig changes.
const sendRedirectsPolicyVersion = "send-redirects/v1"

// KeepSendRedirects reports whether the configuration with this AppliedStateID
// keeps the router default. It does not read sendRedirectsEnv, so that a
// restored configuration keeps the setting it was applied with. An ID without
// the setting belongs to a release that did not render the leaf.
func KeepSendRedirects(appliedStateID string) bool {
	return !slices.Contains(strings.Fields(appliedStateID), sendRedirectsEnv+"=false")
}

// SendRedirectsStateID identifies the send-redirects policy version and the
// effective opt-out, for common.ReconcilerOptions.AppliedStateID: when either
// changes, the agent applies an unchanged NodeNetworkConfig again after its
// restart.
func SendRedirectsStateID() string {
	return fmt.Sprintf("%s %s=%t", sendRedirectsPolicyVersion, sendRedirectsEnv, os.Getenv(sendRedirectsEnv) == "true")
}

// disableSendRedirects sets send-redirects to false on every bridge, VXLAN,
// VLAN, GRE and GRETap that the agent creates in the namespace and its VRFs, so
// that the router does not steer hosts to another next hop with ICMP redirects.
func disableSendRedirects(ns *Namespace) {
	all := []*Interfaces{ns.Interfaces}
	for i := range ns.VRFs {
		all = append(all, ns.VRFs[i].Interfaces)
	}
	for _, intfs := range all {
		if intfs == nil {
			continue
		}
		for i := range intfs.Bridges {
			ipv4Stack(&intfs.Bridges[i].NetworkStack).SendRedirects = types.ToPtr(false)
		}
		for i := range intfs.VXLANs {
			ipv4Stack(&intfs.VXLANs[i].NetworkStack).SendRedirects = types.ToPtr(false)
		}
		for i := range intfs.VLANs {
			ipv4Stack(&intfs.VLANs[i].NetworkStack).SendRedirects = types.ToPtr(false)
		}
		for i := range intfs.GREs {
			ipv4Stack(&intfs.GREs[i].NetworkStack).SendRedirects = types.ToPtr(false)
		}
		for i := range intfs.GRETaps {
			ipv4Stack(&intfs.GRETaps[i].NetworkStack).SendRedirects = types.ToPtr(false)
		}
	}
}

func ipv4Stack(stack **NetworkStack) *NetworkStackV4 {
	if *stack == nil {
		*stack = &NetworkStack{}
	}
	if (*stack).IPv4 == nil {
		(*stack).IPv4 = &NetworkStackV4{}
	}
	return (*stack).IPv4
}

func (m *Manager) createVXLAN(
	name string, br *Bridge, intfs *Interfaces,
	vni, mtu int, hairpin, neighSuppress bool,
) {
	vxlan := VXLAN{
		Name:          name,
		VNI:           vni,
		MTU:           &mtu,
		Port:          types.ToPtr(vxlanPort),
		Local:         types.ToPtr(m.baseConfig.VTEPLoopbackIP),
		Learning:      types.ToPtr(false),
		LinkInterface: types.ToPtr(underlayInterfaceName),
		Ethernet: &Ethernet{
			MacAddress: m.generateUnderlayMAC(),
		},
		NetworkStack: &NetworkStack{
			IPv6: &NetworkStackV6{
				AddrGenMode: types.ToPtr(NoLinkLocal),
			},
		},
	}
	intfs.VXLANs = append(intfs.VXLANs, vxlan)

	slave := BridgeSlave{
		Name:             name,
		Learning:         types.ToPtr(false),
		NeighborSuppress: &neighSuppress,
		Hairpin:          &hairpin,
	}
	br.Slaves = append(br.Slaves, slave)
}

func (m *Manager) createVLAN(vlanID, mtu int, disableSegmentation bool, br *Bridge, intfs *Interfaces) *VLAN {
	vlan := VLAN{
		Name:          fmt.Sprintf("%s%d", vlanPrefix, vlanID),
		MTU:           &mtu,
		VlanID:        vlanID,
		LinkInterface: m.baseConfig.TrunkInterfaceName,
		NetworkStack: &NetworkStack{
			IPv6: &NetworkStackV6{
				AddrGenMode: types.ToPtr(NoLinkLocal),
			},
		},
	}
	if m.SupportsSegmentationOffload() {
		tso := !disableSegmentation
		gso := !disableSegmentation
		vlan.TSOEnabled = &tso
		vlan.GSOEnabled = &gso
	} else if disableSegmentation {
		m.logger.Info("DisableSegmentation requested, but this feature is unsupported on this node", "vlanID", vlanID)
	}

	intfs.VLANs = append(intfs.VLANs, vlan)

	slave := BridgeSlave{
		Name: vlan.Name,
	}
	br.Slaves = append(br.Slaves, slave)

	return &intfs.VLANs[len(intfs.VLANs)-1]
}

// flipMirrorDirection swaps ingress<->egress. It translates the workload-
// perspective direction (ingress = to-workload, egress = from-workload) into the
// interface-relative direction of a workload-facing port (the L2 `vlan.<id>`
// access port), whose ingress/egress are inverted relative to the workload.
func flipMirrorDirection(direction string) string {
	switch direction {
	case string(v1alpha1.MirrorDirectionIngress):
		return string(v1alpha1.MirrorDirectionEgress)
	case string(v1alpha1.MirrorDirectionEgress):
		return string(v1alpha1.MirrorDirectionIngress)
	default:
		return direction
	}
}

// createMirrorTraffic appends a <mirror-traffic> action+filter for an ACL. The
// direction is the interface-relative direction to program on `from` (already
// translated from the workload-perspective MirrorACL.Direction by the caller).
func (*Manager) createMirrorTraffic(ns *Namespace, from, direction string, acl *v1alpha1.MirrorACL) {
	if ns.MTraffic == nil {
		ns.MTraffic = &MirrorTraffic{}
	}

	filterKey := from + "-" + direction + "-" + acl.MirrorDestination

	var filter *MTrafficFilter
	for i := range ns.MTraffic.Filters {
		f := &ns.MTraffic.Filters[i]
		if f.Name == filterKey {
			filter = f
			break
		}
	}

	if filter == nil {
		ns.MTraffic.Actions = append(ns.MTraffic.Actions, MTrafficAction{
			From:      from,
			Direction: direction,
			To:        acl.MirrorDestination,
			Filter:    &filterKey,
		})

		ns.MTraffic.Filters = append(ns.MTraffic.Filters, MTrafficFilter{
			Name: filterKey,
		})
		filter = &ns.MTraffic.Filters[len(ns.MTraffic.Filters)-1]
	}

	matcher := MTrafficMatcher{
		Protocol: acl.TrafficMatch.Protocol,
	}

	var address *string
	if acl.TrafficMatch.SrcPrefix != nil {
		if strings.Contains(*acl.TrafficMatch.SrcPrefix, "/") {
			matcher.SrcPrefix = acl.TrafficMatch.SrcPrefix
		} else {
			matcher.SrcAddress = acl.TrafficMatch.SrcPrefix
		}
		address = acl.TrafficMatch.SrcPrefix
	}
	if acl.TrafficMatch.DstPrefix != nil {
		if strings.Contains(*acl.TrafficMatch.DstPrefix, "/") {
			matcher.DstPrefix = acl.TrafficMatch.DstPrefix
		} else {
			matcher.DstAddress = acl.TrafficMatch.DstPrefix
		}
		address = acl.TrafficMatch.DstPrefix
	}

	if acl.TrafficMatch.SrcPort != nil {
		matcher.SrcPort = types.ToPtr(int(*acl.TrafficMatch.SrcPort))
	}
	if acl.TrafficMatch.DstPort != nil {
		matcher.DstPort = types.ToPtr(int(*acl.TrafficMatch.DstPort))
	}

	filterRule := MTrafficFilterRule{
		ID: len(filter.Rules) + 1,
	}

	if address != nil && strings.Contains(*address, ":") {
		filterRule.IPv6 = &matcher
	} else {
		filterRule.IPv4 = &matcher
	}

	filter.Rules = append(filter.Rules, filterRule)
}
