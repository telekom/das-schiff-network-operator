package agent_cra_frr //nolint:revive

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/config"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/garp"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/common"
)

func TestConvertAcceptGratuitousARP(t *testing.T) {
	a := &CRAFRRConfigApplier{baseConfig: &config.BaseConfig{}}
	yes, no := true, false
	for _, tt := range []struct {
		name    string
		accept  bool
		env     string
		applied string // ID of the configuration, default: the current one
		want    *bool
	}{
		{name: "unset keeps the CRA-FRR default"},
		{name: "network opts in", accept: true, want: &yes},
		{name: "variable rejects", env: "never", want: &no},
		{name: "network opt-in beats variable", accept: true, env: "never", want: &yes},
		{name: "restored configuration keeps its override", env: "never", applied: "garp/v1 NWOP_L2_ACCEPT_GARP=always", want: &yes},
		{name: "restored configuration keeps the default", env: "never", applied: "garp/v1 NWOP_L2_ACCEPT_GARP="},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NWOP_L2_ACCEPT_GARP", tt.env)
			state := garp.AppliedStateID()
			if tt.applied != "" {
				state = tt.applied
			}
			cfg := &v1alpha1.NodeNetworkConfig{Spec: v1alpha1.NodeNetworkConfigSpec{
				Layer2s: map[string]v1alpha1.Layer2{"501": {VLAN: 501, AcceptGratuitousARP: tt.accept}},
			}}
			cfg.Annotations = map[string]string{common.AppliedStateAnnotation: state}
			nlCfg := a.convertNodeConfigToNetlink(cfg)
			require.Len(t, nlCfg.Layer2s, 1)
			require.Equal(t, tt.want, nlCfg.Layer2s[0].AcceptGratuitousARP)
		})
	}
}
