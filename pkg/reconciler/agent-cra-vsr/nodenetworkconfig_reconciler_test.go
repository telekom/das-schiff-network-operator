package agent_cra_vsr //nolint:revive

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A changed override must change the ID, otherwise the common reconciler skips
// the apply of an unchanged NodeNetworkConfig and the router keeps the old leaf.
func TestAppliedStateIDFollowsOverrides(t *testing.T) {
	t.Setenv("NWOP_L2_ACCEPT_GARP", "")
	t.Setenv("NWOP_SEND_REDIRECTS", "")
	base := appliedStateID()

	t.Setenv("NWOP_SEND_REDIRECTS", "true")
	require.NotEqual(t, base, appliedStateID(), "send-redirects opt-out")

	t.Setenv("NWOP_SEND_REDIRECTS", "")
	t.Setenv("NWOP_L2_ACCEPT_GARP", "always")
	require.NotEqual(t, base, appliedStateID(), "gratuitous ARP override")

	t.Setenv("NWOP_L2_ACCEPT_GARP", "")
	require.Equal(t, base, appliedStateID())
}
