package main

import (
	"errors"
	"testing"

	"github.com/vishvananda/netlink"

	"github.com/telekom/das-schiff-network-operator/pkg/nl"
)

type fakeBridgeSyncer struct {
	acceptGARP  map[int]bool
	arpRefresh  []int
	suppression []int
}

func (f *fakeBridgeSyncer) EnsureARPRefresh(id int) { f.arpRefresh = append(f.arpRefresh, id) }

func (f *fakeBridgeSyncer) SetAcceptGratuitousARP(id int, accept bool) { f.acceptGARP[id] = accept }

func (f *fakeBridgeSyncer) EnsureNeighborSuppression(bridgeID, _ int) error {
	f.suppression = append(f.suppression, bridgeID)
	return nil
}

func TestRejectGratuitousARPOnlyTightensExistingBridges(t *testing.T) {
	linkByName := func(name string) (netlink.Link, error) {
		switch name {
		case "l2.100":
			return &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 10}}, nil
		case "l2.200":
			return &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 20}}, nil
		case "l2.300":
			return &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 30}}, nil
		}
		return nil, errors.New("not found")
	}
	accept, reject := true, false
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AcceptGratuitousARP: &reject},
		{VlanID: 200, AcceptGratuitousARP: &accept},
		{VlanID: 300},
		{VlanID: 400, AcceptGratuitousARP: &reject}, // not created yet
	}}

	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}}
	rejectGratuitousARP(cfg, syncer, linkByName)

	if got, ok := syncer.acceptGARP[10]; len(syncer.acceptGARP) != 1 || !ok || got {
		t.Errorf("policies set: %v, want only bridge 10 rejecting", syncer.acceptGARP)
	}
}

func TestReconcileNeighborSyncSetsGARPPolicyOnEveryBridge(t *testing.T) {
	links := map[string]netlink.Link{
		"l2.100":   &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 10}},
		"vlan.100": &netlink.Vlan{LinkAttrs: netlink.LinkAttrs{Index: 11}},
		"l2.200":   &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 20}},
		"l2.300":   &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 30}},
	}
	linkByName := func(name string) (netlink.Link, error) {
		if l, ok := links[name]; ok {
			return l, nil
		}
		return nil, errors.New("not found")
	}
	reject := false
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AnycastGateways: []string{"10.0.0.1/24"}, AcceptGratuitousARP: &reject},
		// Lost its anycast gateways while switching to rejection.
		{VlanID: 200, AcceptGratuitousARP: &reject},
		{VlanID: 300},
	}}

	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}}
	reconcileNeighborSync(cfg, syncer, linkByName)

	want := map[int]bool{10: false, 20: false, 30: true}
	for id, accept := range want {
		if got, ok := syncer.acceptGARP[id]; !ok || got != accept {
			t.Errorf("bridge %d: accept gratuitous ARP = %v (set %v), want %v", id, got, ok, accept)
		}
	}
	if len(syncer.arpRefresh) != 1 || syncer.arpRefresh[0] != 10 || len(syncer.suppression) != 1 || syncer.suppression[0] != 10 {
		t.Errorf("ARP refresh %v, suppression %v: want only the anycast bridge 10", syncer.arpRefresh, syncer.suppression)
	}
}
