package netplan

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/sirupsen/logrus"
	"sigs.k8s.io/yaml"

	apinetplan "github.com/telekom/das-schiff-network-operator/api/netplan"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/diff"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/maps"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/merge"
	"github.com/telekom/das-schiff-network-operator/pkg/network/net"
)

// The netplan data types live in the api module so the CRD types do not depend
// on this package; the aliases keep existing users of this package compiling.
type (
	RawDevice    = apinetplan.RawDevice
	Device       = apinetplan.Device
	State        = apinetplan.State
	NetworkState = apinetplan.NetworkState
)

func NewEmptyState() State {
	return State{
		Network: NetworkState{
			Ethernets: make(map[string]Device),
			Modems:    make(map[string]Device),
			Wifis:     make(map[string]Device),
			Bridges:   make(map[string]Device),
			Bonds:     make(map[string]Device),
			Tunnels:   make(map[string]Device),
			VLans:     make(map[string]Device),
			VRFs:      make(map[string]Device),
			Dummies:   make(map[string]Device),
			Version:   2, //nolint:mnd
		},
	}
}
func GetInterfaceTypeStatePath(t net.InterfaceType) string {
	return fmt.Sprintf("network.%ss", t.String())
}

type StateDeviceIteratorItem struct {
	Name   string
	Device Device
	Type   net.InterfaceType
}
type StateDeviceIterator struct {
	items       []StateDeviceIteratorItem
	state       *State
	currentItem int
}

func IsEmpty(s *State) bool {
	return cmp.Equal(s, NewEmptyState(), cmpopts.EquateEmpty())
}
func DeviceIterator(s *State) StateDeviceIterator {
	items := make([]StateDeviceIteratorItem, 0)
	add := func(t net.InterfaceType, n string, d Device) {
		items = append(items, StateDeviceIteratorItem{Type: t, Name: n, Device: d})
	}

	maps.ForEach(s.Network.Ethernets, func(name string, device Device) { add(net.InterfaceTypeEthernet, name, device) })
	maps.ForEach(s.Network.Modems, func(name string, device Device) { add(net.InterfaceTypeModem, name, device) })
	maps.ForEach(s.Network.Wifis, func(name string, device Device) { add(net.InterfaceTypeWifi, name, device) })
	maps.ForEach(s.Network.Bridges, func(name string, device Device) { add(net.InterfaceTypeBridge, name, device) })
	maps.ForEach(s.Network.Bonds, func(name string, device Device) { add(net.InterfaceTypeBond, name, device) })
	maps.ForEach(s.Network.Tunnels, func(name string, device Device) { add(net.InterfaceTypeTunnel, name, device) })
	maps.ForEach(s.Network.VLans, func(name string, device Device) { add(net.InterfaceTypeVLan, name, device) })
	maps.ForEach(s.Network.VRFs, func(name string, device Device) { add(net.InterfaceTypeVRF, name, device) })
	maps.ForEach(s.Network.Dummies, func(name string, device Device) { add(net.InterfaceTypeDummy, name, device) })

	return StateDeviceIterator{
		state:       s,
		items:       items,
		currentItem: -1,
	}
}
func (di *StateDeviceIterator) HasNext() bool {
	return di.currentItem+1 < len(di.items)
}
func (di *StateDeviceIterator) Next() StateDeviceIteratorItem {
	di.currentItem++
	return di.items[di.currentItem]
}
func (di *StateDeviceIterator) Apply(i StateDeviceIteratorItem) {
	switch i.Type {
	case net.InterfaceTypeEthernet:
		di.state.Network.Ethernets[i.Name] = i.Device
	case net.InterfaceTypeModem:
		di.state.Network.Modems[i.Name] = i.Device
	case net.InterfaceTypeWifi:
		di.state.Network.Wifis[i.Name] = i.Device
	case net.InterfaceTypeBridge:
		di.state.Network.Bridges[i.Name] = i.Device
	case net.InterfaceTypeBond:
		di.state.Network.Bonds[i.Name] = i.Device
	case net.InterfaceTypeTunnel:
		di.state.Network.Tunnels[i.Name] = i.Device
	case net.InterfaceTypeVLan:
		di.state.Network.VLans[i.Name] = i.Device
	case net.InterfaceTypeVRF:
		di.state.Network.VRFs[i.Name] = i.Device
	case net.InterfaceTypeDummy:
		di.state.Network.Dummies[i.Name] = i.Device
	}
}

func NewState(raw string) (State, error) {
	var state State
	if err := yaml.Unmarshal([]byte(raw), &state); err != nil {
		return state, fmt.Errorf("failed to unmarshal YAML: %w", err)
	}
	return state, nil
}
func Equals(s, target *State) bool {
	return s.Network.Version == target.Network.Version &&
		maps.AreEqual(s.Network.Ethernets, target.Network.Ethernets) &&
		maps.AreEqual(s.Network.VLans, target.Network.VLans) &&
		maps.AreEqual(s.Network.Bonds, target.Network.Bonds) &&
		maps.AreEqual(s.Network.Bridges, target.Network.Bridges)
}
func SanitizeDeviceName(name string) string {
	return strings.ReplaceAll(name, ".", "\\.")
}

// GetRemovedVirtualInterfaces returns the virtual interfaces (VLANs, bonds, bridges) that
// exist in source but no longer exist in target, i.e. interfaces removed from the desired
// configuration. Only these must be deleted before running `netplan apply`: netplan does
// not clean up orphaned virtual interfaces on its own. Interfaces that merely changed are
// reconfigured in place by netplan/networkctl, so deleting them would needlessly flush
// their neighbor/FDB tables and disrupt live traffic (e.g. EVPN type-2 withdrawal).
func GetRemovedVirtualInterfaces(source, target *State) []net.Interface {
	log := logrus.WithField("name", "netplan")
	result := make([]net.Interface, 0)
	collect := func(t net.InterfaceType, sourceMap, targetMap map[string]Device) {
		for sourceKey := range sourceMap {
			if _, targetExists := targetMap[sourceKey]; !targetExists {
				log.Infof("virtual interface %s was removed", sourceKey)
				result = append(result, net.Interface{Type: t, Name: sourceKey})
			}
		}
	}

	collect(net.InterfaceTypeVLan, source.Network.VLans, target.Network.VLans)
	collect(net.InterfaceTypeBond, source.Network.Bonds, target.Network.Bonds)
	collect(net.InterfaceTypeBridge, source.Network.Bridges, target.Network.Bridges)

	return result
}

func mergeDevice(d *Device, d2 Device) error {
	var newRaw *bytes.Buffer
	var err error
	if newRaw, err = merge.YAML([][]byte{d.Raw, d2.Raw}, true); err != nil {
		return fmt.Errorf("failed to merge YAMLS: %w", err)
	}
	d.Raw = newRaw.Bytes()
	return nil
}
func Merge(s, s2 *State) error {
	mergeDevices := func(sourceMap, targetMap map[string]Device) error {
		for key, val := range targetMap {
			if sourceVal, exist := sourceMap[key]; exist {
				if err := mergeDevice(&sourceVal, val); err != nil {
					return err
				}
				sourceMap[key] = sourceVal
			} else {
				sourceMap[key] = val
			}
		}
		return nil
	}
	var err error
	err = mergeDevices(s.Network.Ethernets, s2.Network.Ethernets)
	if err != nil {
		return err
	}
	err = mergeDevices(s.Network.VLans, s2.Network.VLans)
	if err != nil {
		return err
	}
	err = mergeDevices(s.Network.Bonds, s2.Network.Bonds)
	if err != nil {
		return err
	}
	err = mergeDevices(s.Network.Bridges, s2.Network.Bridges)
	if err != nil {
		return err
	}
	return nil
}
func FindOverrides(s, s2 *State) (string, error) {
	result, err := diff.FindYAMLOverrides([]byte(s.YAML()), []byte(s2.YAML()))
	if err != nil {
		return "", fmt.Errorf("failed to find YAML overrides: %w", err)
	}
	return result.String(), nil
}
