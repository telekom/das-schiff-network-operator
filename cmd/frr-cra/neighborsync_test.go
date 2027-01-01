package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"

	"github.com/telekom/das-schiff-network-operator/pkg/nl"
)

type fakeBridgeSyncer struct {
	acceptGARP     map[int]bool
	arpRefresh     []int
	suppression    []int
	suppressionErr error
}

func (f *fakeBridgeSyncer) EnsureARPRefresh(id int) { f.arpRefresh = append(f.arpRefresh, id) }

func (f *fakeBridgeSyncer) SetAcceptGratuitousARP(id int, accept bool) { f.acceptGARP[id] = accept }

func (f *fakeBridgeSyncer) EnsureNeighborSuppression(bridgeID, _ int) error {
	f.suppression = append(f.suppression, bridgeID)
	return f.suppressionErr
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
		return nil, netlink.LinkNotFoundError{}
	}
	accept, reject := true, false
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AcceptGratuitousARP: &reject},
		{VlanID: 200, AcceptGratuitousARP: &accept},
		{VlanID: 300},
		{VlanID: 400, AcceptGratuitousARP: &reject}, // not created yet
	}}

	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}}
	if err := rejectGratuitousARP(cfg, syncer, linkByName); err != nil {
		t.Fatalf("rejectGratuitousARP: %v", err)
	}

	if got, ok := syncer.acceptGARP[10]; len(syncer.acceptGARP) != 1 || !ok || got {
		t.Errorf("policies set: %v, want only bridge 10 rejecting", syncer.acceptGARP)
	}
}

func TestRejectGratuitousARPPropagatesBridgeLookupErrors(t *testing.T) {
	reject := false
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AcceptGratuitousARP: &reject},
	}}
	linkByName := func(string) (netlink.Link, error) {
		return nil, errors.New("netlink dump interrupted")
	}
	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}}

	err := rejectGratuitousARP(cfg, syncer, linkByName)
	if err == nil || !strings.Contains(err.Error(), "netlink dump interrupted") {
		t.Fatalf("expected bridge lookup error, got %v", err)
	}
	if len(syncer.acceptGARP) != 0 {
		t.Errorf("policies set after failed lookup: %v, want none", syncer.acceptGARP)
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
	if err := reconcileNeighborSync(cfg, syncer, linkByName); err != nil {
		t.Fatalf("reconcileNeighborSync: %v", err)
	}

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

func TestReconcileNeighborSyncReturnsBridgeLookupErrors(t *testing.T) {
	accept := true
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AcceptGratuitousARP: &accept},
	}}
	linkByName := func(name string) (netlink.Link, error) {
		return nil, errors.New("netlink dump interrupted")
	}
	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}}

	err := reconcileNeighborSync(cfg, syncer, linkByName)
	if err == nil || !strings.Contains(err.Error(), "netlink dump interrupted") {
		t.Fatalf("expected bridge lookup error, got %v", err)
	}
}

func TestReconcileNeighborSyncKeepsBestEffortSetup(t *testing.T) {
	accept := true
	links := map[string]netlink.Link{
		"l2.100":   &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 10}},
		"l2.200":   &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Index: 20}},
		"vlan.200": &netlink.Vlan{LinkAttrs: netlink.LinkAttrs{Index: 21}},
	}
	linkByName := func(name string) (netlink.Link, error) {
		if l, ok := links[name]; ok {
			return l, nil
		}
		return nil, errors.New("not found")
	}
	cfg := &nl.NetlinkConfiguration{Layer2s: []nl.Layer2Information{
		{VlanID: 100, AnycastGateways: []string{"10.0.0.1/24"}, AcceptGratuitousARP: &accept}, // vlan missing
		{VlanID: 200, AnycastGateways: []string{"10.0.1.1/24"}, AcceptGratuitousARP: &accept},
	}}
	syncer := &fakeBridgeSyncer{acceptGARP: map[int]bool{}, suppressionErr: errors.New("suppression failed")}

	if err := reconcileNeighborSync(cfg, syncer, linkByName); err != nil {
		t.Fatalf("reconcileNeighborSync: %v", err)
	}
	want := map[int]bool{10: true, 20: true}
	for id, accept := range want {
		if got, ok := syncer.acceptGARP[id]; !ok || got != accept {
			t.Errorf("bridge %d: accept gratuitous ARP = %v (set %v), want %v", id, got, ok, accept)
		}
	}
	if len(syncer.arpRefresh) != 2 || len(syncer.suppression) != 1 || syncer.suppression[0] != 20 {
		t.Errorf("ARP refresh %v, suppression %v: want both ARP refreshes and suppression for bridge 20", syncer.arpRefresh, syncer.suppression)
	}
}
