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

package agent_cra_vsr //nolint:revive

import (
	"context"
	"fmt"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	cra "github.com/telekom/das-schiff-network-operator/pkg/cra-vsr"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/garp"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/common"
)

// CRAVSRConfigApplier implements the common.ConfigApplier interface for CRA-VSR.
type CRAVSRConfigApplier struct {
	craManager *cra.Manager
	logger     logr.Logger
}

// ApplyConfig applies the network configuration using CRA-VSR manager.
func (a *CRAVSRConfigApplier) ApplyConfig(ctx context.Context, cfg *v1alpha1.NodeNetworkConfig) error {
	keepSendRedirects := cra.KeepSendRedirects(cfg.Annotations[common.AppliedStateAnnotation])
	if err := a.craManager.ApplyConfiguration(ctx, resolveGratuitousARP(cfg, a.logger), keepSendRedirects); err != nil {
		return fmt.Errorf("error applying cra configuration: %w", err)
	}
	return nil
}

// ConfigPresent implements common.ConfigChecker: a restarted router loses the
// configuration, and nothing else tells the agent.
func (a *CRAVSRConfigApplier) ConfigPresent(ctx context.Context) (bool, error) {
	present, err := a.craManager.ConfigPresent(ctx)
	if err != nil {
		return false, fmt.Errorf("error checking cra configuration: %w", err)
	}
	return present, nil
}

// appliedStateID covers every policy and environment override that changes how
// the CRA-VSR agent renders an unchanged NodeNetworkConfig.
func appliedStateID() string {
	return garp.AppliedStateID() + " " + cra.SendRedirectsStateID()
}

// resolveGratuitousARP returns the spec of cfg with the effective gratuitous ARP
// setting on every Layer 2 network. CRA-VSR rejects unless the network or the
// NWOP_L2_ACCEPT_GARP that cfg was applied with asks for it.
func resolveGratuitousARP(cfg *v1alpha1.NodeNetworkConfig, logger logr.Logger) *v1alpha1.NodeNetworkConfigSpec {
	spec := cfg.Spec.DeepCopy()
	for name, l2 := range spec.Layer2s {
		accept := garp.Resolve(l2.AcceptGratuitousARP, cfg.Annotations[common.AppliedStateAnnotation], logger)
		l2.AcceptGratuitousARP = accept != nil && *accept
		spec.Layer2s[name] = l2
	}
	return spec
}

// NodeNetworkConfigReconciler wraps the common reconciler with CRA-VSR specific logic.
type NodeNetworkConfigReconciler struct {
	*common.NodeNetworkConfigReconciler
}

// NewNodeNetworkConfigReconciler creates a new NodeNetworkConfigReconciler for CRA-VSR.
func NewNodeNetworkConfigReconciler(
	craManager *cra.Manager,
	clusterClient client.Client,
	logger logr.Logger,
	nodeNetworkConfigPath string,
) (*NodeNetworkConfigReconciler, error) {
	configApplier := &CRAVSRConfigApplier{
		craManager: craManager,
		logger:     logger,
	}

	commonReconciler, err := common.NewNodeNetworkConfigReconciler(
		clusterClient,
		logger,
		configApplier,
		nodeNetworkConfigPath,
		common.ReconcilerOptions{
			RestoreOnReconcileFailure: false, // VSR cannot commit invalid configs
			LocalASN:                  craManager.LocalASN(),
			AppliedStateID:            appliedStateID(),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("error creating common reconciler: %w", err)
	}

	return &NodeNetworkConfigReconciler{
		NodeNetworkConfigReconciler: commonReconciler,
	}, nil
}
