package agent_cra_vsr //nolint:revive

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/garp"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/common"
)

func TestResolveGratuitousARP(t *testing.T) {
	for _, tt := range []struct {
		name    string
		accept  bool
		env     string
		applied string // ID of the configuration, default: the current one
		want    bool
	}{
		{name: "default rejects"},
		{name: "network opts in", accept: true, want: true},
		{name: "variable restores old default", env: "always", want: true},
		{name: "variable rejects", env: "never"},
		{name: "network opt-in beats variable", accept: true, env: "never", want: true},
		{name: "unknown variable value keeps default", env: "true"},
		{name: "restored configuration keeps accepting", env: "never", applied: "garp/v1 NWOP_L2_ACCEPT_GARP=always", want: true},
		{name: "restored configuration keeps the default", env: "always", applied: "garp/v1 NWOP_L2_ACCEPT_GARP="},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(garp.Env, tt.env)
			state := garp.AppliedStateID()
			if tt.applied != "" {
				state = tt.applied
			}
			cfg := &v1alpha1.NodeNetworkConfig{Spec: v1alpha1.NodeNetworkConfigSpec{
				Layer2s: map[string]v1alpha1.Layer2{"501": {VLAN: 501, AcceptGratuitousARP: tt.accept}},
			}}
			cfg.Annotations = map[string]string{common.AppliedStateAnnotation: state}

			spec := resolveGratuitousARP(cfg, logr.Discard())
			require.Equal(t, tt.want, spec.Layer2s["501"].AcceptGratuitousARP)
			require.Equal(t, tt.accept, cfg.Spec.Layer2s["501"].AcceptGratuitousARP, "the saved spec must stay as it is")
		})
	}
}
