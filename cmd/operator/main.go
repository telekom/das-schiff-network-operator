/*
Copyright 2024.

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

//nolint:gci
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.) //nolint:gci
	// to ensure that exec-entrypoint and run can make use of them.
	"github.com/open-policy-agent/cert-controller/pkg/rotator"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	networkv1alpha1 "github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	networkconnector "github.com/telekom/das-schiff-network-operator/api/v1alpha1/network-connector"
	intentctrl "github.com/telekom/das-schiff-network-operator/controllers/intent"
	operator2 "github.com/telekom/das-schiff-network-operator/controllers/operator"
	"github.com/telekom/das-schiff-network-operator/controllers/platform"
	intentreconciler "github.com/telekom/das-schiff-network-operator/pkg/reconciler/intent"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/operator"
	"github.com/telekom/das-schiff-network-operator/pkg/utils"
	"github.com/telekom/das-schiff-network-operator/pkg/version"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(networkv1alpha1.AddToScheme(scheme))
	utilruntime.Must(networkconnector.AddToScheme(scheme))
	//+kubebuilder:scaffold:scheme
}

type operatorConfig struct {
	apiTimeout                   string
	configTimeout                string
	preconfigTimeout             string
	maxUpdating                  int
	disableCertRotation          bool
	disableRestartOnCertRefresh  bool
	processImportsAsStaticRoutes bool
	enableIntentReconciler       bool
	intentNamespace              string
	garpAdminGroups              string
	healthAddr                   string
	metricsAddr                  string
	webhookAddr                  string
	leaderElectionID             string
	zapOpts                      zap.Options
}

func parseFlags() *operatorConfig {
	cfg := &operatorConfig{
		zapOpts: zap.Options{
			Development: true,
		},
	}

	flag.StringVar(&cfg.apiTimeout, "api-timeout", operator.DefaultTimeout,
		"Timeout for Kubernetes API connections (default: 60s).")
	flag.StringVar(&cfg.preconfigTimeout, "preconfig-timeout", operator.DefaultPreconfigTimout,
		"Timeout for NodeConfig reconciliation process, when agent DID NOT picked the work yet")
	flag.StringVar(&cfg.configTimeout, "config-timeout", operator.DefaultConfigTimeout,
		"Timeout for NodeConfig reconciliation process, when agent picked the work")
	flag.IntVar(&cfg.maxUpdating, "max-updating", 1,
		"Configures how many nodes can be updated simultaneously when rolling update is performed.")
	flag.BoolVar(&cfg.disableCertRotation, "disable-cert-rotation", false,
		"Disables certificate rotation if set true.")
	flag.BoolVar(&cfg.disableRestartOnCertRefresh, "disable-restart-on-cert-rotation", false,
		"Disables operator's restart after certificates refresh was performed.")
	flag.BoolVar(&cfg.processImportsAsStaticRoutes, "process-imports-as-static-routes", false,
		"If set to true, the operator will process imports as static routes.")
	flag.BoolVar(&cfg.enableIntentReconciler, "enable-intent-reconciler", false,
		"Enable the intent-based reconciler (network-connector.sylvaproject.org CRDs). Disables legacy ConfigReconciler when active.")
	flag.StringVar(&cfg.intentNamespace, "intent-namespace", "default",
		"Namespace to watch for intent CRDs. Empty string means all namespaces (cluster-wide). "+
			"Defaults to 'default' to avoid accidentally reconciling CRDs from all namespaces on first deployment.")
	flag.StringVar(&cfg.garpAdminGroups, "garp-admin-groups", networkconnector.DefaultGratuitousARPAdminGroup,
		"Comma-separated Kubernetes user groups allowed to enable spec.acceptGratuitousARP or change Network segments.")
	flag.StringVar(&cfg.healthAddr, "health-addr", ":7085",
		"bind address of health/readiness probes")
	flag.StringVar(&cfg.metricsAddr, "metrics-addr", ":7084",
		"bind address of metrics endpoint")
	flag.StringVar(&cfg.webhookAddr, "webhook-addr", ":7443",
		"bind address of the webhook server")
	flag.StringVar(&cfg.leaderElectionID, "leader-election-id", "network-operator",
		"ID for leader election")

	cfg.zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	return cfg
}

func main() {
	version.Get().Print(os.Args[0])

	cfg := parseFlags()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&cfg.zapOpts)))
	networkconnector.SetGratuitousARPAdminGroups(strings.Split(cfg.garpAdminGroups, ","))

	host, portStr, err := net.SplitHostPort(cfg.webhookAddr)
	if err != nil {
		setupLog.Error(err, "invalid webhook address")
		os.Exit(1)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		setupLog.Error(err, "invalid webhook address")
		os.Exit(1)
	}

	certDir := "/tmp/k8s-webhook-server/serving-certs"
	certPath := filepath.Join(certDir, "tls.crt")
	keyPath := filepath.Join(certDir, "tls.key")

	options := ctrl.Options{
		Scheme:                  scheme,
		LeaderElection:          true,
		LeaderElectionID:        cfg.leaderElectionID,
		LeaderElectionNamespace: utils.GetNamespace(),
		Metrics: metricsserver.Options{
			BindAddress: cfg.metricsAddr,
		},
		HealthProbeBindAddress: cfg.healthAddr,
		WebhookServer: webhook.NewServer(webhook.Options{
			Host:    host,
			Port:    port,
			CertDir: certDir,
			TLSOpts: []func(*tls.Config){
				func(c *tls.Config) {
					c.MinVersion = tls.VersionTLS13
					c.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
						cert, err := tls.LoadX509KeyPair(certPath, keyPath)
						if err != nil {
							return nil, fmt.Errorf("webhook cert not yet available: %w", err)
						}
						return &cert, nil
					}
				},
			},
		}),
	}

	clientConfig := ctrl.GetConfigOrDie()
	mgr, err := ctrl.NewManager(clientConfig, options)
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("webhook-cert", func(_ *http.Request) error {
		if _, err := os.Stat(certPath); err != nil {
			return fmt.Errorf("webhook cert not yet available: %w", err)
		}
		return nil
	}); err != nil {
		setupLog.Error(err, "unable to set up webhook cert readiness check")
		os.Exit(1)
	}

	if !cfg.disableCertRotation {
		if err := setupRotator(mgr, cfg.disableRestartOnCertRefresh); err != nil {
			setupLog.Error(err, "failed to setup add Rotator")
			os.Exit(1)
		}
	}

	// Register all controllers and webhooks BEFORE starting the manager.
	// controller-runtime requires SetupWithManager calls to happen before
	// mgr.Start() so that informers are properly registered and started.
	if err := setupReconcilers(mgr, cfg); err != nil {
		setupLog.Error(err, "unable to setup reconcilers")
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(ctrl.SetupSignalHandler())

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		cancel()
		setupLog.Error(err, "manager error")
		os.Exit(1)
	}
	cancel()
}

func setupRotator(mgr ctrl.Manager, disableRestartOnCertRefresh bool) error {
	webhooks := []rotator.WebhookInfo{
		{
			Name: "network-operator-validating-webhook-configuration",
			Type: rotator.Validating,
		},
		{
			Name: "network-operator-mutating-webhook-configuration",
			Type: rotator.Mutating,
		},
	}

	podNamespace := utils.GetNamespace()
	baseName := "network-operator-webhook"
	serviceName := fmt.Sprintf("%s-service", baseName)
	secretName := fmt.Sprintf("%s-server-cert", baseName)

	setupFinished := make(chan struct{})
	setupLog.Info("setting up cert rotation")
	if err := rotator.AddRotator(mgr, &rotator.CertRotator{
		SecretKey: types.NamespacedName{
			Namespace: podNamespace,
			Name:      secretName,
		},
		CertDir:                "/tmp/k8s-webhook-server/serving-certs",
		CAName:                 "network-operator-ca",
		CAOrganization:         "network-operator",
		DNSName:                fmt.Sprintf("%s.%s.svc", serviceName, podNamespace),
		ExtraDNSNames:          []string{fmt.Sprintf("%s.%s.svc.cluster.local", serviceName, podNamespace)},
		IsReady:                setupFinished,
		RequireLeaderElection:  true,
		Webhooks:               webhooks,
		RestartOnSecretRefresh: !disableRestartOnCertRefresh,
	}); err != nil {
		close(setupFinished)
		return fmt.Errorf("unable to set up cert rotation: %w", err)
	}

	return nil
}

func setupReconcilers(mgr manager.Manager, cfg *operatorConfig) error {
	apiTimoutVal, err := time.ParseDuration(cfg.apiTimeout)
	if err != nil {
		return fmt.Errorf("error parsing API timeout value %s: %w", cfg.apiTimeout, err)
	}

	if cfg.enableIntentReconciler {
		return setupIntentReconciler(mgr, apiTimoutVal, cfg)
	}

	return setupLegacyReconcilers(mgr, apiTimoutVal, cfg)
}

func setupIntentReconciler(mgr manager.Manager, apiTimeout time.Duration, cfg *operatorConfig) error {
	ir, err := intentreconciler.NewReconciler(
		mgr.GetClient(),
		mgr.GetLogger().WithName("IntentReconciler"),
		apiTimeout,
		cfg.intentNamespace,
		mgr.GetEventRecorder("intent-reconciler"),
	)
	if err != nil {
		return fmt.Errorf("unable to create intent reconciler: %w", err)
	}

	if err = (&intentctrl.Controller{
		Client:     mgr.GetClient(),
		Scheme:     mgr.GetScheme(),
		Reconciler: ir,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create intent controller: %w", err)
	}

	// InterfaceConfig controller stays in the operator — it produces
	// NodeNetplanConfig resources which are our own CRD, not opinionated.
	// MetalLB and Coil controllers are separate binaries (cmd/platform-*/).
	if err = (&platform.InterfaceConfigReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Log:    mgr.GetLogger().WithName("InterfaceConfigReconciler"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create InterfaceConfig controller: %w", err)
	}

	if err = (&networkv1alpha1.VRFRouteConfiguration{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for VRFRouteConfiguration: %w", err)
	}
	if err = (&networkv1alpha1.Layer2NetworkConfiguration{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Layer2NetworkConfiguration: %w", err)
	}

	if err = (&networkconnector.Network{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Network: %w", err)
	}
	if err = (&networkconnector.VRF{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for VRF: %w", err)
	}
	if err = (&networkconnector.Layer2Attachment{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Layer2Attachment: %w", err)
	}
	if err = (&networkconnector.Inbound{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Inbound: %w", err)
	}
	if err = (&networkconnector.Outbound{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Outbound: %w", err)
	}
	if err = (&networkconnector.BGPPeering{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for BGPPeering: %w", err)
	}
	if err = (&networkconnector.Collector{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Collector: %w", err)
	}
	if err = (&networkconnector.Destination{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Destination: %w", err)
	}
	if err = (&networkconnector.TrafficMirror{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for TrafficMirror: %w", err)
	}
	if err = (&networkconnector.PodNetwork{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for PodNetwork: %w", err)
	}
	if err = (&networkconnector.AnnouncementPolicy{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for AnnouncementPolicy: %w", err)
	}
	if err = (&networkconnector.InterfaceConfig{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for InterfaceConfig: %w", err)
	}

	setupLog.Info("intent reconciler enabled — legacy ConfigReconciler disabled")
	return nil
}

func setupLegacyReconcilers(mgr manager.Manager, apiTimeout time.Duration, cfg *operatorConfig) error {
	configTimeoutVal, err := time.ParseDuration(cfg.configTimeout)
	if err != nil {
		return fmt.Errorf("error parsing config timeout value %s: %w", cfg.configTimeout, err)
	}

	preconfigTimeoutVal, err := time.ParseDuration(cfg.preconfigTimeout)
	if err != nil {
		return fmt.Errorf("error parsing preconfig timeout value %s: %w", cfg.preconfigTimeout, err)
	}

	cr, err := operator.NewConfigReconciler(mgr.GetClient(), mgr.GetLogger().WithName("ConfigReconciler"), apiTimeout)
	if err != nil {
		return fmt.Errorf("unable to create config reconciler reconciler: %w", err)
	}

	importMode := operator.ImportModeImport
	if cfg.processImportsAsStaticRoutes {
		importMode = operator.ImportModeStaticRoute
	}

	ncr, err := operator.NewNodeConfigReconciler(mgr.GetClient(), mgr.GetLogger().WithName("NodeConfigReconciler"), apiTimeout, configTimeoutVal, preconfigTimeoutVal, mgr.GetScheme(), cfg.maxUpdating, importMode)
	if err != nil {
		return fmt.Errorf("unable to create node reconciler: %w", err)
	}

	initialSetup := newOnLeaderElectionEvent(cr)
	if err := mgr.Add(initialSetup); err != nil {
		return fmt.Errorf("error adding on leader election event to the manager: %w", err)
	}

	if err = (&operator2.ConfigReconciler{
		Client:     mgr.GetClient(),
		Scheme:     mgr.GetScheme(),
		Reconciler: cr,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create Config controller: %w", err)
	}

	if err = (&operator2.RevisionReconciler{
		Client:     mgr.GetClient(),
		Scheme:     mgr.GetScheme(),
		Reconciler: ncr,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create RoutingTable controller: %w", err)
	}

	if err = (&networkv1alpha1.VRFRouteConfiguration{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for VRFRouteConfiguration: %w", err)
	}
	if err = (&networkv1alpha1.Layer2NetworkConfiguration{}).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create webhook for Layer2NetworkConfiguration: %w", err)
	}

	return nil
}

type onLeaderElectionEvent struct {
	cr *operator.ConfigReconciler
}

func newOnLeaderElectionEvent(cr *operator.ConfigReconciler) *onLeaderElectionEvent {
	return &onLeaderElectionEvent{
		cr: cr,
	}
}

func (*onLeaderElectionEvent) NeedLeaderElection() bool {
	return true
}

func (e *onLeaderElectionEvent) Start(ctx context.Context) error {
	if err := e.cr.ReconcileDebounced(ctx); err != nil {
		return fmt.Errorf("error configuring initial configuration revision: %w", err)
	}
	return nil
}
