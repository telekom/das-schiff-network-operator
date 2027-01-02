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

// Package common provides shared functionality for node network config reconcilers.
package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/healthcheck"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/operator"
)

const (
	// DefaultNodeNetworkConfigPath is the default path to store the current config.
	DefaultNodeNetworkConfigPath = "/opt/network-operator/current-config.yaml"
	// NodeNetworkConfigFilePerm is the file permission for the config file.
	NodeNetworkConfigFilePerm = 0o600
	// TaintRemovalRequeueTime is the delay before retrying taint removal after a conflict.
	TaintRemovalRequeueTime = 30 * time.Second
	// ConfigCheckRequeueTime is the delay before asking a ConfigChecker again that
	// could not answer, for example because the router is still booting.
	ConfigCheckRequeueTime = 5 * time.Second
	// maxTargetAwayApplies is the number of applies in a row in which the target
	// may go away before the configuration counts as invalid.
	maxTargetAwayApplies = 3
	// AppliedStateAnnotation holds, on the saved NodeNetworkConfig, the
	// ReconcilerOptions.AppliedStateID it was applied with.
	AppliedStateAnnotation = "network.t-caas.telekom.com/applied-state-id"
)

// ConfigApplier is an interface for applying network configuration.
// Each agent implements this interface with its own logic.
type ConfigApplier interface {
	// ApplyConfig applies the network configuration. If the agent has an
	// AppliedStateID, the AppliedStateAnnotation of cfg holds the one to render
	// with: the current ID, or for a restore the ID cfg was applied with.
	ApplyConfig(ctx context.Context, cfg *v1alpha1.NodeNetworkConfig) error
}

// ConfigChecker is an optional interface of a ConfigApplier whose target can lose
// its configuration while the agent keeps running.
type ConfigChecker interface {
	// ConfigPresent reports whether the target still has the configuration of
	// the last ApplyConfig. An error means that the target is away or not ready
	// for an apply.
	ConfigPresent(ctx context.Context) (bool, error)
}

// ReconcilerOptions contains configuration options for the reconciler.
type ReconcilerOptions struct {
	// RestoreOnReconcileFailure controls whether to restore the previous config
	// when reconciliation fails. Set to true for agents like FRR where invalid
	// configs can be partially applied. Set to false for agents like VSR where
	// invalid configs cannot be committed.
	RestoreOnReconcileFailure bool

	// LocalASN is the local (platform-side) BGP autonomous system number the
	// agent is configured with (base config localASN). It is surfaced onto the
	// node's NodeNetworkConfig.status.asNumber so the operator can report the
	// server ASN on BGPPeering status. Zero means unset (nothing is surfaced).
	LocalASN int

	// AppliedStateID identifies what, besides the spec, decides how the agent
	// renders a NodeNetworkConfig: policy versions and environment overrides.
	// A saved configuration applied under another ID is applied again, so a
	// changed policy or override reaches the existing configuration.
	AppliedStateID string
}

// NodeNetworkConfigReconciler handles the common reconciliation logic for NodeNetworkConfig.
type NodeNetworkConfigReconciler struct {
	client                    client.Client
	logger                    logr.Logger
	healthChecker             healthcheck.HealthCheckerInterface
	configApplier             ConfigApplier
	NodeNetworkConfig         *v1alpha1.NodeNetworkConfig
	NodeNetworkConfigPath     string
	restoreOnReconcileFailure bool
	localASN                  int64
	appliedStateID            string

	// targetAwayApplies counts the applies of targetAwayConfig in a row in
	// which the target went away.
	targetAwayConfig  string
	targetAwayApplies int
}

// NewNodeNetworkConfigReconciler creates a new NodeNetworkConfigReconciler.
func NewNodeNetworkConfigReconciler(
	clusterClient client.Client,
	logger logr.Logger,
	configApplier ConfigApplier,
	nodeNetworkConfigPath string,
	opts ReconcilerOptions,
) (*NodeNetworkConfigReconciler, error) {
	reconciler := &NodeNetworkConfigReconciler{
		client:                    clusterClient,
		logger:                    logger,
		configApplier:             configApplier,
		NodeNetworkConfigPath:     nodeNetworkConfigPath,
		restoreOnReconcileFailure: opts.RestoreOnReconcileFailure,
		localASN:                  int64(opts.LocalASN),
		appliedStateID:            opts.AppliedStateID,
	}

	nc, err := healthcheck.LoadConfig(healthcheck.NetHealthcheckFile)
	if err != nil {
		return nil, fmt.Errorf("error loading networking healthcheck config: %w", err)
	}

	tcpDialer := healthcheck.NewTCPDialer(nc.Timeout)
	reconciler.healthChecker, err = healthcheck.NewHealthChecker(
		reconciler.client,
		healthcheck.NewDefaultHealthcheckToolkit(tcpDialer),
		nc)
	if err != nil {
		return nil, fmt.Errorf("error creating networking healthchecker: %w", err)
	}

	reconciler.NodeNetworkConfig, err = ReadNodeNetworkConfig(reconciler.NodeNetworkConfigPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("error reading NodeNetworkConfig from disk: %w", err)
	}

	return reconciler, nil
}

// Reconcile performs the main reconciliation logic for NodeNetworkConfig.
// Returns a Result indicating whether a requeue is needed (e.g., for retrying taint removal).
func (r *NodeNetworkConfigReconciler) Reconcile(ctx context.Context) (ctrl.Result, error) {
	// get NodeNetworkConfig from apiserver
	cfg, err := r.fetchNodeConfig(ctx)
	if err != nil {
		// discard IsNotFound error
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Surface the agent's local (platform-side) ASN onto the node's status so
	// the operator can report the server ASN on BGPPeering status. This is done
	// in-band with the existing status writes below (no separate API call) so it
	// can never block config provisioning. asnNeedsWrite forces a status write in
	// the already-provisioned fast path when the stored ASN is out of date (e.g.
	// first run after upgrade, or a cleared value when localASN is unset).
	asnNeedsWrite := cfg.Status.ASNumber != r.localASN
	cfg.Status.ASNumber = r.localASN

	// Ask before every apply, not only before skipping one: the target may be
	// booting again.
	present, err := r.configPresent(ctx)
	if err != nil {
		r.logger.Error(err, "failed to check the applied configuration, will retry")
		return ctrl.Result{RequeueAfter: ConfigCheckRequeueTime}, nil
	}

	unchanged := r.savedConfigEquals(cfg)
	if unchanged && present {
		// replace in-memory working NodeNetworkConfig and store it on the disk
		if err := r.storeConfig(cfg, r.NodeNetworkConfigPath); err != nil {
			return ctrl.Result{}, fmt.Errorf("error saving NodeNetworkConfig status: %w", err)
		}

		// The resolved configuration is already provisioned; acknowledge any new provenance.
		if cfg.Status.ConfigStatus != operator.StatusProvisioned || asnNeedsWrite || !configAcknowledged(cfg) {
			if err := SetStatus(ctx, r.client, cfg, operator.StatusProvisioned, r.logger); err != nil {
				return ctrl.Result{}, fmt.Errorf("error setting NodeNetworkConfig status: %w", err)
			}
		}

		// Attempt taint removal if not yet done (best-effort, don't fail on error)
		if !r.healthChecker.TaintsRemoved() {
			if err := r.healthChecker.RemoveTaints(ctx); err != nil {
				r.logger.Error(err, "failed to remove taints from node, will retry on next reconciliation")
				// Requeue after a short delay to retry taint removal
				return ctrl.Result{RequeueAfter: TaintRemovalRequeueTime}, nil
			}
		}

		return ctrl.Result{}, nil
	}

	// NodeNetworkConfig is invalid - discard
	if configRejected(cfg) {
		return ctrl.Result{}, r.skipInvalid(ctx, cfg, present)
	}

	if unchanged {
		// The target lost it. As after an agent restart without a saved config:
		// apply, check the health, and retry until both succeed.
		r.logger.Info("the applied configuration is gone, applying it again", "name", cfg.Name)
		r.NodeNetworkConfig = nil
	}

	result, err := r.processConfig(ctx, cfg)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("error while processing NodeNetworkConfig: %w", err)
	}

	// replace in-memory working NodeNetworkConfig and store it on the disk
	if err := r.storeConfig(cfg, r.NodeNetworkConfigPath); err != nil {
		return ctrl.Result{}, fmt.Errorf("error saving NodeNetworkConfig status: %w", err)
	}

	return result, nil
}

// configPresent asks the target for the last applied configuration, if the
// applier can. An error means that the target cannot take an apply now.
func (r *NodeNetworkConfigReconciler) configPresent(ctx context.Context) (bool, error) {
	checker, ok := r.configApplier.(ConfigChecker)
	if !ok {
		return true, nil
	}
	present, err := checker.ConfigPresent(ctx)
	if err != nil {
		return false, fmt.Errorf("error checking the applied configuration: %w", err)
	}
	return present, nil
}

// retryApply reports whether a failed apply says nothing about cfg, because the
// target went away. If that happens maxTargetAwayApplies times in a row with the
// same cfg, cfg may be the cause.
func (r *NodeNetworkConfigReconciler) retryApply(ctx context.Context, cfg *v1alpha1.NodeNetworkConfig) bool {
	if _, err := r.configPresent(ctx); err == nil {
		return false
	}
	if id := cfg.Spec.Revision + "/" + cfg.Spec.ConfigHash; id != r.targetAwayConfig {
		r.targetAwayConfig, r.targetAwayApplies = id, 0
	}
	r.targetAwayApplies++
	return r.targetAwayApplies < maxTargetAwayApplies
}

// skipInvalid handles a NodeNetworkConfig that was rejected before. If the target
// lost the previous configuration meanwhile, that one is applied again.
func (r *NodeNetworkConfigReconciler) skipInvalid(ctx context.Context, cfg *v1alpha1.NodeNetworkConfig, present bool) error {
	r.logger.Info("skipping invalid NodeNetworkConfig", "name", cfg.Name)
	if present {
		return nil
	}
	return r.restoreNodeNetworkConfig(ctx)
}

// savedConfigEquals reports whether cfg was applied before with the current AppliedStateID.
func (r *NodeNetworkConfigReconciler) savedConfigEquals(cfg *v1alpha1.NodeNetworkConfig) bool {
	return r.NodeNetworkConfig != nil && r.NodeNetworkConfig.Annotations[AppliedStateAnnotation] == r.appliedStateID &&
		sameAppliedConfig(r.NodeNetworkConfig.Spec, cfg.Spec)
}

func configRejected(cfg *v1alpha1.NodeNetworkConfig) bool {
	return cfg.Status.ConfigStatus == operator.StatusInvalid && configAttempted(cfg) && !cfg.HasSuccessfulConfig()
}

func sameAppliedConfig(current, desired v1alpha1.NodeNetworkConfigSpec) bool {
	if desired.ConfigHash == "" {
		return current.ConfigHash == "" && current.Revision == desired.Revision
	}
	if current.ConfigHash != "" {
		return current.ConfigHash == desired.ConfigHash
	}
	// Upgrading a saved configuration should not reapply unchanged network settings.
	current.Revision, desired.Revision = "", ""
	current.ConfigHash, desired.ConfigHash = "", ""
	current.ConfigUpdateTime, desired.ConfigUpdateTime = nil, nil
	return equality.Semantic.DeepEqual(current, desired)
}

func configAcknowledged(cfg *v1alpha1.NodeNetworkConfig) bool {
	return cfg.Status.LastAppliedRevision == cfg.Spec.Revision &&
		cfg.Status.LastAppliedConfigHash == cfg.Spec.ConfigHash &&
		cfg.Status.LastSuccessfulRevision == cfg.Spec.Revision &&
		cfg.Status.LastSuccessfulConfigHash == cfg.Spec.ConfigHash
}

func configAttempted(cfg *v1alpha1.NodeNetworkConfig) bool {
	return cfg.Spec.Revision == cfg.Status.LastAppliedRevision &&
		(cfg.Spec.ConfigHash == "" || cfg.Spec.ConfigHash == cfg.Status.LastAppliedConfigHash)
}

// withAppliedState returns cfg marked with the current AppliedStateID.
func (r *NodeNetworkConfigReconciler) withAppliedState(cfg *v1alpha1.NodeNetworkConfig) *v1alpha1.NodeNetworkConfig {
	if r.appliedStateID == "" {
		return cfg
	}
	cfg = cfg.DeepCopy()
	metav1.SetMetaDataAnnotation(&cfg.ObjectMeta, AppliedStateAnnotation, r.appliedStateID)
	return cfg
}

func (r *NodeNetworkConfigReconciler) storeConfig(
	cfg *v1alpha1.NodeNetworkConfig,
	path string,
) error {
	r.NodeNetworkConfig = r.withAppliedState(cfg)

	// save working NodeNetworkConfig
	c, err := json.MarshalIndent(*r.NodeNetworkConfig, "", " ")
	if err != nil {
		panic(err)
	}

	if err = os.WriteFile(path, c, NodeNetworkConfigFilePerm); err != nil {
		return fmt.Errorf("error saving NodeNetworkConfig status: %w", err)
	}

	return nil
}

func (r *NodeNetworkConfigReconciler) fetchNodeConfig(
	ctx context.Context,
) (*v1alpha1.NodeNetworkConfig, error) {
	cfg := &v1alpha1.NodeNetworkConfig{}

	err := r.client.Get(ctx, types.NamespacedName{Name: os.Getenv(healthcheck.NodenameEnv)}, cfg)
	if err != nil {
		return nil, fmt.Errorf("error getting NodeConfig: %w", err)
	}

	return cfg, nil
}

func (r *NodeNetworkConfigReconciler) invalidateNodeNetworkConfig(
	ctx context.Context,
	cfg *v1alpha1.NodeNetworkConfig,
	reason string,
	errorMsg string,
) error {
	r.logger.Info("invalidating NodeNetworkConfig", "name", cfg.Name, "reason", reason, "error", errorMsg)

	if err := SetStatusWithError(ctx, r.client, cfg, operator.StatusInvalid, errorMsg, r.logger); err != nil {
		return fmt.Errorf("error invalidating NodeNetworkConfig: %w", err)
	}

	return nil
}

func (r *NodeNetworkConfigReconciler) invalidateAndRestore(
	ctx context.Context,
	cfg *v1alpha1.NodeNetworkConfig,
	reason string,
	errorMsg string,
) error {
	if err := r.invalidateNodeNetworkConfig(ctx, cfg, reason, errorMsg); err != nil {
		return err
	}

	// try to restore previously known good NodeNetworkConfig
	r.logger.Info("restoring previous NodeNetworkConfig")
	if err := r.restoreNodeNetworkConfig(ctx); err != nil {
		return fmt.Errorf("error restoring NodeNetworkConfig: %w", err)
	}

	return nil
}

func (r *NodeNetworkConfigReconciler) restoreNodeNetworkConfig(ctx context.Context) error {
	if r.NodeNetworkConfig == nil {
		return nil
	}

	if err := r.doReconciliation(ctx, r.NodeNetworkConfig); err != nil {
		return fmt.Errorf("error restoring NodeNetworkConfig: %w", err)
	}

	r.logger.Info("restored last known valid NodeNetworkConfig")

	return nil
}

func (r *NodeNetworkConfigReconciler) checkHealth(ctx context.Context) (ctrl.Result, error) {
	if err := r.healthChecker.CheckInterfaces(); err != nil {
		_ = r.healthChecker.UpdateReadinessCondition(ctx, corev1.ConditionFalse, healthcheck.ReasonInterfaceCheckFailed, err.Error())
		return ctrl.Result{}, fmt.Errorf("error checking network interfaces: %w", err)
	}

	if err := r.healthChecker.CheckReachability(); err != nil {
		_ = r.healthChecker.UpdateReadinessCondition(ctx, corev1.ConditionFalse, healthcheck.ReasonReachabilityFailed, err.Error())
		return ctrl.Result{}, fmt.Errorf("error checking network reachability: %w", err)
	}

	if err := r.healthChecker.CheckAPIServer(ctx); err != nil {
		_ = r.healthChecker.UpdateReadinessCondition(ctx, corev1.ConditionFalse, healthcheck.ReasonAPIServerFailed, err.Error())
		return ctrl.Result{}, fmt.Errorf("error checking API Server reachability: %w", err)
	}

	// All checks passed - update condition to healthy
	if err := r.healthChecker.UpdateReadinessCondition(ctx, corev1.ConditionTrue, healthcheck.ReasonHealthChecksPassed, "All network operator health checks passed"); err != nil {
		r.logger.Error(err, "failed to update network operator readiness condition")
	}

	// Taint removal is best-effort and should not fail the health check.
	// If it fails, request a requeue to retry taint removal.
	if !r.healthChecker.TaintsRemoved() {
		if err := r.healthChecker.RemoveTaints(ctx); err != nil {
			r.logger.Error(err, "failed to remove taints from node, will retry on next reconciliation")
			return ctrl.Result{RequeueAfter: TaintRemovalRequeueTime}, nil
		}
	}

	return ctrl.Result{}, nil
}

func (r *NodeNetworkConfigReconciler) processConfig(
	ctx context.Context,
	cfg *v1alpha1.NodeNetworkConfig,
) (ctrl.Result, error) {
	// set NodeNetworkConfig status as provisioning
	if err := SetStatus(ctx, r.client, cfg, operator.StatusProvisioning, r.logger); err != nil {
		return ctrl.Result{}, fmt.Errorf("error setting NodeNetworkConfig status %s: %w", operator.StatusProvisioning, err)
	}

	// reconcile NodeNetworkConfig
	if err := r.doReconciliation(ctx, r.withAppliedState(cfg)); err != nil {
		if r.retryApply(ctx, cfg) {
			return ctrl.Result{}, fmt.Errorf("reconciler error: %w", err)
		}
		reconcileErrMsg := err.Error()
		// if reconciliation failed set NodeNetworkConfig's status as invalid
		if r.restoreOnReconcileFailure {
			// restore last known working NodeNetworkConfig (for agents like FRR where
			// invalid configs can be partially applied)
			if restoreErr := r.invalidateAndRestore(ctx, cfg, "reconciliation failed", reconcileErrMsg); restoreErr != nil {
				return ctrl.Result{}, fmt.Errorf("error restoring NodeNetworkConfig: %w", restoreErr)
			}
		} else {
			// no need to restore the config, the new one has not been applied
			// (for agents like VSR where invalid configs cannot be committed)
			if invalidateErr := r.invalidateNodeNetworkConfig(ctx, cfg, "reconciliation failed", reconcileErrMsg); invalidateErr != nil {
				return ctrl.Result{}, fmt.Errorf("error invalidating NodeNetworkConfig: %w", invalidateErr)
			}
		}

		return ctrl.Result{}, fmt.Errorf("reconciler error: %w", err)
	}

	// check if node is healthy after reconciliation
	result, err := r.checkHealth(ctx)
	if err != nil {
		healthErrMsg := err.Error()
		// if node is not healthy set NodeNetworkConfig's status as invalid
		// and restore last known working NodeNetworkConfig
		if restoreErr := r.invalidateAndRestore(ctx, cfg, "healthcheck failed", healthErrMsg); restoreErr != nil {
			return ctrl.Result{}, fmt.Errorf("failed to restore NodeNetworkConfig: %w", restoreErr)
		}

		return ctrl.Result{}, fmt.Errorf("healthcheck error (previous NodeNetworkConfig restored): %w", err)
	}

	r.targetAwayApplies = 0

	// set NodeNetworkConfig status as provisioned (valid)
	if err := SetStatus(ctx, r.client, cfg, operator.StatusProvisioned, r.logger); err != nil {
		return ctrl.Result{}, fmt.Errorf("error setting NodeNetworkConfig status %s: %w", operator.StatusProvisioned, err)
	}

	return result, nil
}

func (r *NodeNetworkConfigReconciler) doReconciliation(
	ctx context.Context,
	nodeCfg *v1alpha1.NodeNetworkConfig,
) error {
	r.logger.Info("config to reconcile", "NodeNetworkConfig", *nodeCfg)

	if err := r.configApplier.ApplyConfig(ctx, nodeCfg); err != nil {
		return fmt.Errorf("error applying configuration: %w", err)
	}

	return nil
}

// ReadNodeNetworkConfig reads and parses a NodeNetworkConfig from a file.
func ReadNodeNetworkConfig(path string) (*v1alpha1.NodeNetworkConfig, error) {
	cfg, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("error reading NodeNetworkConfig: %w", err)
	}

	nodeNetworkConfig := &v1alpha1.NodeNetworkConfig{}
	if err := json.Unmarshal(cfg, nodeNetworkConfig); err != nil {
		return nil, fmt.Errorf("error unmarshalling NodeNetworkConfig: %w", err)
	}

	return nodeNetworkConfig, nil
}

// SetStatus updates the status of a NodeNetworkConfig.
func SetStatus(
	ctx context.Context,
	c client.Client,
	cfg *v1alpha1.NodeNetworkConfig,
	status string,
	logger logr.Logger,
) error {
	return SetStatusWithError(ctx, c, cfg, status, "", logger)
}

// SetStatusWithError updates the status of a NodeNetworkConfig with an optional error message.
func SetStatusWithError(
	ctx context.Context,
	c client.Client,
	cfg *v1alpha1.NodeNetworkConfig,
	status string,
	errorMsg string,
	logger logr.Logger,
) error {
	logger.Info("setting NodeNetworkConfig status", "name", cfg.Name, "status", status)

	if status == operator.StatusProvisioned {
		cfg.Status.LastSuccessfulRevision = cfg.Spec.Revision
		cfg.Status.LastSuccessfulConfigHash = cfg.Spec.ConfigHash
	} else if cfg.Status.ConfigStatus == operator.StatusProvisioned && cfg.Status.LastAppliedRevision != "" {
		cfg.Status.LastSuccessfulRevision = cfg.Status.LastAppliedRevision
		cfg.Status.LastSuccessfulConfigHash = cfg.Status.LastAppliedConfigHash
	}
	cfg.Status.ConfigStatus = status
	cfg.Status.LastUpdate = metav1.Now()

	if status == operator.StatusProvisioned || status == operator.StatusInvalid {
		cfg.Status.LastAppliedRevision = cfg.Spec.Revision
		cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
	}

	// Set or clear error message based on status
	if status == operator.StatusInvalid {
		cfg.Status.ErrorMessage = errorMsg
	} else {
		cfg.Status.ErrorMessage = ""
	}

	if err := c.Status().Update(ctx, cfg); err != nil {
		return fmt.Errorf("error updating NodeNetworkConfig status: %w", err)
	}

	return nil
}

// GetNodeNetworkConfig returns the current in-memory NodeNetworkConfig.
func (r *NodeNetworkConfigReconciler) GetNodeNetworkConfig() *v1alpha1.NodeNetworkConfig {
	return r.NodeNetworkConfig
}
