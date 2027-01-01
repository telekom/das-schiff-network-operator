package nl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigureBridgeArpAccept(t *testing.T) {
	old := procSysNetPath
	procSysNetPath = t.TempDir()
	t.Cleanup(func() { procSysNetPath = old })
	for _, dir := range []string{"ipv4/conf", "ipv4/neigh", "ipv6/neigh"} {
		require.NoError(t, os.MkdirAll(filepath.Join(procSysNetPath, dir, "l2.501"), 0o755))
	}
	arpAccept := filepath.Join(procSysNetPath, "ipv4", "conf", "l2.501", "arp_accept")

	accept, reject := true, false
	for _, tt := range []struct {
		name   string
		accept *bool
		want   string
	}{
		{name: "unset keeps legacy accept", want: "1"},
		{name: "reject", accept: &reject, want: "0"},
		{name: "accept", accept: &accept, want: "1"},
	} {
		require.NoError(t, (&Manager{}).configureBridge("l2.501", tt.accept))
		got, err := os.ReadFile(arpAccept)
		require.NoError(t, err)
		require.Equal(t, tt.want, string(got), tt.name)
	}
}

func TestCheckGratuitousARPPolicy(t *testing.T) {
	old := procSysNetPath
	procSysNetPath = t.TempDir()
	t.Cleanup(func() { procSysNetPath = old })
	all := filepath.Join(procSysNetPath, "ipv4", "conf", "all")
	require.NoError(t, os.MkdirAll(all, 0o755))

	accept, reject := true, false
	accepting := &NetlinkConfiguration{Layer2s: []Layer2Information{{VlanID: 501}, {VlanID: 502, AcceptGratuitousARP: &accept}}}
	rejecting := &NetlinkConfiguration{Layer2s: []Layer2Information{{VlanID: 501}, {VlanID: 502, AcceptGratuitousARP: &reject}}}

	require.NoError(t, os.WriteFile(filepath.Join(all, "arp_accept"), []byte("1\n"), 0o600))
	require.NoError(t, (&Manager{}).CheckGratuitousARPPolicy(accepting))
	require.ErrorContains(t, (&Manager{}).CheckGratuitousARPPolicy(rejecting), "VLAN 502: net.ipv4.conf.all.arp_accept is 1")

	require.NoError(t, os.WriteFile(filepath.Join(all, "arp_accept"), []byte("0\n"), 0o600))
	require.NoError(t, (&Manager{}).CheckGratuitousARPPolicy(rejecting))
}
