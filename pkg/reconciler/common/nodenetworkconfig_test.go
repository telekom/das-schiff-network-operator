package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-logr/logr"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/healthcheck"
	mock_healthcheck "github.com/telekom/das-schiff-network-operator/pkg/healthcheck/mock"
	mock_common "github.com/telekom/das-schiff-network-operator/pkg/reconciler/common/mock"
	"github.com/telekom/das-schiff-network-operator/pkg/reconciler/operator"
)

const testNodeName = "test-node"

var (
	logger  logr.Logger
	tmpPath string
	scheme  *runtime.Scheme
)

func TestCommon(t *testing.T) {
	RegisterFailHandler(Fail)
	logger = ctrl.Log.WithName("common-test")
	tmpPath = t.TempDir()

	scheme = runtime.NewScheme()
	Expect(v1alpha1.AddToScheme(scheme)).To(Succeed())

	RunSpecs(t, "Common Reconciler Suite")
}

var _ = BeforeSuite(func() {
	Expect(os.Setenv("NODE_NAME", testNodeName)).To(Succeed())
})

var _ = AfterSuite(func() {
	Expect(os.Unsetenv("NODE_NAME")).To(Succeed())
})

func createTestNodeNetworkConfig(revision string) *v1alpha1.NodeNetworkConfig {
	return &v1alpha1.NodeNetworkConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: testNodeName,
		},
		Spec: v1alpha1.NodeNetworkConfigSpec{
			Revision: revision,
		},
		Status: v1alpha1.NodeNetworkConfigStatus{},
	}
}

func saveNodeNetworkConfigToFile(cfg *v1alpha1.NodeNetworkConfig, path string) error {
	data, err := json.MarshalIndent(cfg, "", " ")
	if err != nil {
		return fmt.Errorf("error marshalling config: %w", err)
	}
	if err := os.WriteFile(path, data, NodeNetworkConfigFilePerm); err != nil {
		return fmt.Errorf("error writing config file: %w", err)
	}
	return nil
}

// mockReconciler creates a reconciler with mocked dependencies for testing.
// It bypasses the healthcheck initialization since we can't easily mock it.
type mockReconciler struct {
	*NodeNetworkConfigReconciler
	mockApplier       *mock_common.MockConfigApplier
	mockHealthChecker *mock_healthcheck.MockHealthCheckerInterface
}

// checkingApplier is a ConfigApplier that also implements ConfigChecker.
type checkingApplier struct {
	ConfigApplier
	present bool
	err     error
}

func (c *checkingApplier) ConfigPresent(context.Context) (bool, error) {
	return c.present, c.err
}

func newMockReconciler(
	mockCtrl *gomock.Controller,
	c client.Client,
	configPath string,
	opts ReconcilerOptions,
) *mockReconciler {
	mockApplier := mock_common.NewMockConfigApplier(mockCtrl)
	mockHealthChecker := mock_healthcheck.NewMockHealthCheckerInterface(mockCtrl)

	reconciler := &NodeNetworkConfigReconciler{
		client:                    c,
		logger:                    logger,
		configApplier:             mockApplier,
		healthChecker:             mockHealthChecker,
		NodeNetworkConfigPath:     configPath,
		restoreOnReconcileFailure: opts.RestoreOnReconcileFailure,
		localASN:                  int64(opts.LocalASN),
		appliedStateID:            opts.AppliedStateID,
	}

	return &mockReconciler{
		NodeNetworkConfigReconciler: reconciler,
		mockApplier:                 mockApplier,
		mockHealthChecker:           mockHealthChecker,
	}
}

// setupHealthyHealthCheck sets up mock expectations for a successful health check.
func (m *mockReconciler) setupHealthyHealthCheck() {
	m.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
	m.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
	m.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(nil)
	m.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionTrue, healthcheck.ReasonHealthChecksPassed, gomock.Any()).Return(nil)
	m.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)
}

// setupHealthyHealthCheckWithTaintRemoval sets up mock expectations for health check with taint removal.
func (m *mockReconciler) setupHealthyHealthCheckWithTaintRemoval() {
	m.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
	m.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
	m.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(nil)
	m.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionTrue, healthcheck.ReasonHealthChecksPassed, gomock.Any()).Return(nil)
	m.mockHealthChecker.EXPECT().TaintsRemoved().Return(false)
	m.mockHealthChecker.EXPECT().RemoveTaints(gomock.Any()).Return(nil)
}

var _ = Describe("NodeNetworkConfigReconciler", func() {
	var (
		mockCtrl   *gomock.Controller
		fakeClient client.Client
		configPath string
	)

	BeforeEach(func() {
		mockCtrl = gomock.NewController(GinkgoT())
		configPath = filepath.Join(tmpPath, "config.yaml")
		// Clean up config file before each test
		_ = os.Remove(configPath)
	})

	AfterEach(func() {
		mockCtrl.Finish()
	})

	Context("ReadNodeNetworkConfig", func() {
		It("should read a valid config file", func() {
			cfg := createTestNodeNetworkConfig("1")
			Expect(saveNodeNetworkConfigToFile(cfg, configPath)).To(Succeed())

			readCfg, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(readCfg.Name).To(Equal(testNodeName))
			Expect(readCfg.Spec.Revision).To(Equal("1"))
		})

		It("should return error for non-existent file", func() {
			_, err := ReadNodeNetworkConfig("/non/existent/path")
			Expect(err).To(HaveOccurred())
		})

		It("should return error for invalid JSON", func() {
			invalidPath := filepath.Join(tmpPath, "invalid.yaml")
			Expect(os.WriteFile(invalidPath, []byte("invalid json"), NodeNetworkConfigFilePerm)).To(Succeed())

			_, err := ReadNodeNetworkConfig(invalidPath)
			Expect(err).To(HaveOccurred())
		})
	})

	Context("configAcknowledged", func() {
		It("should require matching attempted and successful revision and hash", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = "saved-config"
			cfg.Status.LastAppliedRevision, cfg.Status.LastSuccessfulRevision = cfg.Spec.Revision, cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash, cfg.Status.LastSuccessfulConfigHash = cfg.Spec.ConfigHash, cfg.Spec.ConfigHash
			Expect(configAcknowledged(cfg)).To(BeTrue())
			for _, field := range []*string{
				&cfg.Status.LastAppliedRevision, &cfg.Status.LastAppliedConfigHash,
				&cfg.Status.LastSuccessfulRevision, &cfg.Status.LastSuccessfulConfigHash,
			} {
				previous := *field
				*field = ""
				Expect(configAcknowledged(cfg)).To(BeFalse())
				*field = previous
			}
		})
	})

	Context("configAttempted", func() {
		It("should require the desired revision and, when present, hash", func() {
			cfg := createTestNodeNetworkConfig("2")
			cfg.Spec.ConfigHash = "same-config"
			cfg.Status.LastAppliedRevision = "1"
			cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
			Expect(configAttempted(cfg)).To(BeFalse())
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			Expect(configAttempted(cfg)).To(BeTrue())
			cfg.Status.LastAppliedConfigHash = "other-config"
			Expect(configAttempted(cfg)).To(BeFalse())
			cfg.Spec.ConfigHash = ""
			Expect(configAttempted(cfg)).To(BeTrue())
			cfg.Status.LastAppliedRevision = "1"
			Expect(configAttempted(cfg)).To(BeFalse())
		})
	})

	Context("SetStatus", func() {
		It("should update status to provisioning", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioning, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioning))
		})

		It("should update status to provisioned and set LastAppliedRevision", func() {
			cfg := createTestNodeNetworkConfig("5")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioned, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(cfg.Status.LastAppliedRevision).To(Equal("5"))
		})

		It("should update status to invalid and set LastAppliedRevision", func() {
			cfg := createTestNodeNetworkConfig("3")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatus(context.Background(), fakeClient, cfg, operator.StatusInvalid, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			Expect(cfg.Status.LastAppliedRevision).To(Equal("3"))
			Expect(cfg.Status.LastSuccessfulRevision).To(BeEmpty())
			Expect(cfg.Status.LastSuccessfulConfigHash).To(BeEmpty())
		})
	})

	Context("SetStatusWithError", func() {
		It("should preserve success across recovery and a failed replacement, but record a later success", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = "first-config"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()

			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioned, logger)).To(Succeed())
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("1"))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal("first-config"))
			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioning, logger)).To(Succeed())
			Expect(SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusInvalid, "recovery failed", logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.HasSuccessfulConfig()).To(BeTrue())
			Expect(cfg.Status.ErrorMessage).To(Equal("recovery failed"))

			cfg.Spec.Revision, cfg.Spec.ConfigHash = "2", "second-config"
			Expect(fakeClient.Update(context.Background(), cfg)).To(Succeed())
			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioning, logger)).To(Succeed())
			Expect(SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusInvalid, "new config rejected", logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.LastAppliedRevision).To(Equal("2"))
			Expect(cfg.Status.LastAppliedConfigHash).To(Equal("second-config"))
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("1"))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal("first-config"))
			Expect(cfg.HasSuccessfulConfig()).To(BeFalse())

			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioned, logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("2"))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal("second-config"))
			Expect(cfg.HasSuccessfulConfig()).To(BeTrue())
		})

		It("should retain a pre-upgrade provisioned acknowledgement before starting recovery", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = "saved-config"
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()

			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioning, logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioning))
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal(cfg.Spec.Revision))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal(cfg.Spec.ConfigHash))
			Expect(cfg.HasSuccessfulConfig()).To(BeTrue())
		})

		It("should retain pre-upgrade success even when the spec already targets another revision", func() {
			cfg := createTestNodeNetworkConfig("2")
			cfg.Spec.ConfigHash = "pending-config"
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision = "1"
			cfg.Status.LastAppliedConfigHash = "applied-config"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()

			Expect(SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioning, logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("1"))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal("applied-config"))
			Expect(SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusInvalid, "new revision failed", logger)).To(Succeed())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.LastAppliedRevision).To(Equal("2"))
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("1"))
			Expect(cfg.HasSuccessfulConfig()).To(BeFalse())
		})

		It("should set error message when status is invalid", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusInvalid, "something broke", logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			Expect(cfg.Status.ErrorMessage).To(Equal("something broke"))
		})

		It("should clear error message when transitioning to provisioned", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ErrorMessage = "previous error"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusProvisioned, "", logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(cfg.Status.ErrorMessage).To(BeEmpty())
		})

		It("should clear error message when transitioning to provisioning", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ErrorMessage = "previous error"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatusWithError(context.Background(), fakeClient, cfg, operator.StatusProvisioning, "", logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioning))
			Expect(cfg.Status.ErrorMessage).To(BeEmpty())
		})

		It("should clear error message via SetStatus wrapper", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ErrorMessage = "stale error"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			err := SetStatus(context.Background(), fakeClient, cfg, operator.StatusProvisioned, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Status.ErrorMessage).To(BeEmpty())
		})
	})

	Context("Reconcile surfaces local ASN on status", func() {
		It("writes status.asNumber in-band with the provisioned status (fast path)", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{LocalASN: 64497})
			r.NodeNetworkConfig = createTestNodeNetworkConfig("1") // same revision → fast path
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())

			fetched := &v1alpha1.NodeNetworkConfig{}
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), fetched)).To(Succeed())
			Expect(fetched.Status.ASNumber).To(Equal(int64(64497)))
		})

		It("clears a stale ASN when the agent has none configured (fail closed)", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.ASNumber = 64497
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{LocalASN: 0})
			r.NodeNetworkConfig = createTestNodeNetworkConfig("1")
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())

			fetched := &v1alpha1.NodeNetworkConfig{}
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), fetched)).To(Succeed())
			Expect(fetched.Status.ASNumber).To(BeZero())
		})
	})

	Context("Reconcile with an AppliedStateID", func() {
		It("applies an unchanged saved config again once when it was applied under another ID", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			// Saved before the agent had this ID, for example before an upgrade
			// or with another NWOP_L2_ACCEPT_GARP.
			Expect(saveNodeNetworkConfigToFile(createTestNodeNetworkConfig("1"), configPath)).To(Succeed())
			saved, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{AppliedStateID: "policy/v2"})
			r.NodeNetworkConfig = saved
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil).Times(1)
			r.setupHealthyHealthCheck()

			_, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())

			stored, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(stored.Annotations).To(HaveKeyWithValue(AppliedStateAnnotation, "policy/v2"))

			// A restart with the same ID skips the unchanged config again.
			restarted := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{AppliedStateID: "policy/v2"})
			restarted.NodeNetworkConfig = stored
			restarted.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)
			_, err = restarted.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		for name, applyFails := range map[string]bool{"apply": true, "health check": false} {
			It("restores the saved config with its own ID when the "+name+" fails after a policy change", func() {
				cfg := createTestNodeNetworkConfig("1")
				// The ID on the cluster object must not count.
				cfg.Annotations = map[string]string{AppliedStateAnnotation: "policy/foreign"}
				cfg.Status.ConfigStatus = operator.StatusProvisioned
				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(cfg).
					WithStatusSubresource(cfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{
					AppliedStateID: "policy/v1", RestoreOnReconcileFailure: applyFails,
				})
				Expect(r.storeConfig(createTestNodeNetworkConfig("1"), configPath)).To(Succeed())
				r.appliedStateID = "policy/v2"

				var applied []string
				r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, c *v1alpha1.NodeNetworkConfig) error {
						applied = append(applied, c.Annotations[AppliedStateAnnotation])
						if applyFails && len(applied) == 1 {
							return errors.New("apply failed")
						}
						return nil
					}).Times(2)
				if !applyFails {
					r.mockHealthChecker.EXPECT().CheckInterfaces().Return(errors.New("interface down"))
					r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, gomock.Any(), gomock.Any()).Return(nil)
				}

				_, err := r.Reconcile(context.Background())
				Expect(err).To(HaveOccurred())
				Expect(applied).To(Equal([]string{"policy/v2", "policy/v1"}))

				stored, err := ReadNodeNetworkConfig(configPath)
				Expect(err).ToNot(HaveOccurred())
				Expect(stored.Annotations).To(HaveKeyWithValue(AppliedStateAnnotation, "policy/v1"))
			})
		}

		It("keeps skipping a config saved without an ID when the agent has none", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = createTestNodeNetworkConfig("1")
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Context("Reconcile with a ConfigChecker", func() {
		var r *mockReconciler
		var checker *checkingApplier

		BeforeEach(func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision, cfg.Status.LastSuccessfulRevision = "1", "1"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()
			r = newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = createTestNodeNetworkConfig("1")
			checker = &checkingApplier{ConfigApplier: r.mockApplier}
			r.configApplier = checker
		})

		It("skips an unchanged config that is still present", func() {
			checker.present = true
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)
			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("does not apply anything while the target is not ready", func() {
			checker.err = errors.New("still booting")
			r.NodeNetworkConfig = nil // a retry after the config was lost
			result, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(ConfigCheckRequeueTime))

			r.NodeNetworkConfig = createTestNodeNetworkConfig("0") // a changed spec
			result, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(ConfigCheckRequeueTime))

			// Once it is back, the changed spec comes first, before any health check.
			checker.err, checker.present = nil, true
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil)
			r.setupHealthyHealthCheck()
			_, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("rejects a new config when the target goes away in 3 applies in a row", func() {
			ctx := context.Background()
			updated := &v1alpha1.NodeNetworkConfig{}
			setRevision := func(revision string) {
				Expect(fakeClient.Get(ctx, client.ObjectKey{Name: testNodeName}, updated)).To(Succeed())
				updated.Spec.Revision = revision
				Expect(fakeClient.Update(ctx, updated)).To(Succeed())
			}
			// reconcile runs on a booted target, which goes away with the apply.
			reconcile := func(revision string, away bool) string {
				checker.err, checker.present = nil, false
				r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, cfg *v1alpha1.NodeNetworkConfig) error {
					Expect(cfg.Spec.Revision).To(Equal(revision))
					if away {
						checker.err = errors.New("no answer")
						return errors.New("session lost")
					}
					return nil
				})
				_, err := r.Reconcile(ctx)
				Expect(err != nil).To(Equal(away))
				Expect(fakeClient.Get(ctx, client.ObjectKey{Name: testNodeName}, updated)).To(Succeed())
				return updated.Status.ConfigStatus
			}

			setRevision("2")
			Expect(reconcile("2", true)).To(Equal(operator.StatusProvisioning))
			Expect(reconcile("2", true)).To(Equal(operator.StatusProvisioning))
			Expect(reconcile("2", true)).To(Equal(operator.StatusInvalid))
			Expect(reconcile("1", false)).To(Equal(operator.StatusInvalid), "the previous config is restored")
			checker.present = true // and not again while it is there
			_, err := r.Reconcile(ctx)
			Expect(err).ToNot(HaveOccurred())

			setRevision("3") // counts from 0
			Expect(reconcile("3", true)).To(Equal(operator.StatusProvisioning))
			Expect(reconcile("3", true)).To(Equal(operator.StatusProvisioning))
			r.setupHealthyHealthCheck()
			Expect(reconcile("3", false)).To(Equal(operator.StatusProvisioned))
			Expect(reconcile("3", true)).To(Equal(operator.StatusProvisioning), "a success resets the count")
		})

		It("applies an unchanged config that is gone, until the node is healthy", func() {
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil).Times(2)
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(errors.New("not up yet"))
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, gomock.Any(), gomock.Any()).Return(nil)
			_, err := r.Reconcile(context.Background())
			Expect(err).To(HaveOccurred())

			checker.present = true
			r.setupHealthyHealthCheck()
			_, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			updated := &v1alpha1.NodeNetworkConfig{}
			Expect(fakeClient.Get(context.Background(), client.ObjectKey{Name: testNodeName}, updated)).To(Succeed())
			Expect(updated.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
		})
	})

	Context("storeConfig", func() {
		It("should store config to file and update in-memory config", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			err := r.storeConfig(cfg, configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig).To(Equal(cfg))

			// Verify file was written
			readCfg, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(readCfg.Spec.Revision).To(Equal("1"))
		})
	})

	Context("doReconciliation", func() {
		It("should call ApplyConfig on the config applier", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			r.mockApplier.EXPECT().
				ApplyConfig(gomock.Any(), cfg).
				Return(nil)

			err := r.doReconciliation(context.Background(), cfg)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should return error when ApplyConfig fails", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			expectedErr := errors.New("apply config failed")
			r.mockApplier.EXPECT().
				ApplyConfig(gomock.Any(), cfg).
				Return(expectedErr)

			err := r.doReconciliation(context.Background(), cfg)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("apply config failed"))
		})
	})

	Context("checkHealth", func() {
		It("should pass when all health checks succeed", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.setupHealthyHealthCheck()

			_, err := r.checkHealth(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("should remove taints when TaintsRemoved returns false", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.setupHealthyHealthCheckWithTaintRemoval()

			_, err := r.checkHealth(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("should return error when CheckInterfaces fails", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(errors.New("interface check failed"))
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonInterfaceCheckFailed, gomock.Any()).Return(nil)

			_, err := r.checkHealth(context.Background())
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("interface check failed"))
		})

		It("should return error when CheckReachability fails", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
			r.mockHealthChecker.EXPECT().CheckReachability().Return(errors.New("reachability check failed"))
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonReachabilityFailed, gomock.Any()).Return(nil)

			_, err := r.checkHealth(context.Background())
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("reachability check failed"))
		})

		It("should return error when CheckAPIServer fails", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
			r.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
			r.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(errors.New("api server check failed"))
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonAPIServerFailed, gomock.Any()).Return(nil)

			_, err := r.checkHealth(context.Background())
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("api server check failed"))
		})

		It("should return requeue result when RemoveTaints fails", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
			r.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
			r.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(nil)
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionTrue, healthcheck.ReasonHealthChecksPassed, gomock.Any()).Return(nil)
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(false)
			r.mockHealthChecker.EXPECT().RemoveTaints(gomock.Any()).Return(errors.New("remove taints failed"))

			result, err := r.checkHealth(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(TaintRemovalRequeueTime))
		})
	})

	Context("restoreNodeNetworkConfig", func() {
		It("should do nothing if NodeNetworkConfig is nil", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = nil

			err := r.restoreNodeNetworkConfig(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("should call ApplyConfig with stored config", func() {
			storedCfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = storedCfg

			r.mockApplier.EXPECT().
				ApplyConfig(gomock.Any(), storedCfg).
				Return(nil)

			err := r.restoreNodeNetworkConfig(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Context("invalidateAndRestore", func() {
		It("should invalidate config and restore previous one", func() {
			currentCfg := createTestNodeNetworkConfig("2")
			storedCfg := createTestNodeNetworkConfig("1")

			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(currentCfg).
				WithStatusSubresource(currentCfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = storedCfg

			// Expect restore to be called with stored config
			r.mockApplier.EXPECT().
				ApplyConfig(gomock.Any(), storedCfg).
				Return(nil)

			err := r.invalidateAndRestore(context.Background(), currentCfg, "test reason", "test error message")
			Expect(err).ToNot(HaveOccurred())
			Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			Expect(currentCfg.Status.ErrorMessage).To(Equal("test error message"))
		})
	})

	Context("processConfig", func() {
		Context("successful reconciliation", func() {
			It("should complete successfully with healthy node", func() {
				cfg := createTestNodeNetworkConfig("1")
				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(cfg).
					WithStatusSubresource(cfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

				// Expect ApplyConfig to succeed
				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), cfg).
					Return(nil)

				// Expect health checks to pass
				r.setupHealthyHealthCheck()

				_, err := r.processConfig(context.Background(), cfg)
				Expect(err).ToNot(HaveOccurred())
				Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			})

			It("should remove taints on first successful reconciliation", func() {
				cfg := createTestNodeNetworkConfig("1")
				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(cfg).
					WithStatusSubresource(cfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), cfg).
					Return(nil)

				r.setupHealthyHealthCheckWithTaintRemoval()

				_, err := r.processConfig(context.Background(), cfg)
				Expect(err).ToNot(HaveOccurred())
				Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			})
		})

		Context("when health check fails after successful reconciliation", func() {
			It("should invalidate and restore previous config", func() {
				currentCfg := createTestNodeNetworkConfig("2")
				storedCfg := createTestNodeNetworkConfig("1")

				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(currentCfg).
					WithStatusSubresource(currentCfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{
					RestoreOnReconcileFailure: true,
				})
				r.NodeNetworkConfig = storedCfg

				// ApplyConfig succeeds for new config
				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), currentCfg).
					Return(nil)

				// Health check fails
				r.mockHealthChecker.EXPECT().CheckInterfaces().Return(errors.New("interface down"))
				r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonInterfaceCheckFailed, gomock.Any()).Return(nil)

				// Restore previous config
				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), storedCfg).
					Return(nil)

				_, err := r.processConfig(context.Background(), currentCfg)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("healthcheck error"))
				Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			})

			It("should invalidate and restore when reachability check fails", func() {
				currentCfg := createTestNodeNetworkConfig("2")
				storedCfg := createTestNodeNetworkConfig("1")

				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(currentCfg).
					WithStatusSubresource(currentCfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
				r.NodeNetworkConfig = storedCfg

				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), currentCfg).
					Return(nil)

				r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
				r.mockHealthChecker.EXPECT().CheckReachability().Return(errors.New("cannot reach gateway"))
				r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonReachabilityFailed, gomock.Any()).Return(nil)

				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), storedCfg).
					Return(nil)

				_, err := r.processConfig(context.Background(), currentCfg)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("healthcheck error"))
				Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			})

			It("should invalidate and restore when API server check fails", func() {
				currentCfg := createTestNodeNetworkConfig("2")
				storedCfg := createTestNodeNetworkConfig("1")

				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithRuntimeObjects(currentCfg).
					WithStatusSubresource(currentCfg).
					Build()

				r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
				r.NodeNetworkConfig = storedCfg

				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), currentCfg).
					Return(nil)

				r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
				r.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
				r.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(errors.New("api server unreachable"))
				r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonAPIServerFailed, gomock.Any()).Return(nil)

				r.mockApplier.EXPECT().
					ApplyConfig(gomock.Any(), storedCfg).
					Return(nil)

				_, err := r.processConfig(context.Background(), currentCfg)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("healthcheck error"))
				Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			})
		})

		Context("RestoreOnReconcileFailure behavior", func() {
			Context("when RestoreOnReconcileFailure is true (FRR-like behavior)", func() {
				It("should restore previous config when reconciliation fails", func() {
					currentCfg := createTestNodeNetworkConfig("2")
					storedCfg := createTestNodeNetworkConfig("1")

					fakeClient = fake.NewClientBuilder().
						WithScheme(scheme).
						WithRuntimeObjects(currentCfg).
						WithStatusSubresource(currentCfg).
						Build()

					r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{
						RestoreOnReconcileFailure: true,
					})
					r.NodeNetworkConfig = storedCfg

					// First call fails (applying new config)
					r.mockApplier.EXPECT().
						ApplyConfig(gomock.Any(), currentCfg).
						Return(errors.New("reconciliation failed"))

					// Second call succeeds (restoring previous config)
					r.mockApplier.EXPECT().
						ApplyConfig(gomock.Any(), storedCfg).
						Return(nil)

					_, err := r.processConfig(context.Background(), currentCfg)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("reconciler error"))
					Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
				})
			})

			Context("when RestoreOnReconcileFailure is false (VSR-like behavior)", func() {
				It("should only invalidate without restoring when reconciliation fails", func() {
					currentCfg := createTestNodeNetworkConfig("2")
					storedCfg := createTestNodeNetworkConfig("1")

					fakeClient = fake.NewClientBuilder().
						WithScheme(scheme).
						WithRuntimeObjects(currentCfg).
						WithStatusSubresource(currentCfg).
						Build()

					r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{
						RestoreOnReconcileFailure: false,
					})
					r.NodeNetworkConfig = storedCfg

					// Only one call - the failing one. No restore should happen.
					r.mockApplier.EXPECT().
						ApplyConfig(gomock.Any(), currentCfg).
						Return(errors.New("reconciliation failed"))

					_, err := r.processConfig(context.Background(), currentCfg)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("reconciler error"))
					Expect(currentCfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
				})
			})
		})
	})

	Context("fetchNodeConfig", func() {
		It("should fetch config from API server", func() {
			cfg := createTestNodeNetworkConfig("1")
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			fetchedCfg, err := r.fetchNodeConfig(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(fetchedCfg.Name).To(Equal(testNodeName))
			Expect(fetchedCfg.Spec.Revision).To(Equal("1"))
		})

		It("should return error when config not found", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			_, err := r.fetchNodeConfig(context.Background())
			Expect(err).To(HaveOccurred())
		})
	})

	Context("UpdateReadinessCondition edge cases", func() {
		It("should continue processing even if UpdateReadinessCondition fails on success path", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(nil)
			r.mockHealthChecker.EXPECT().CheckReachability().Return(nil)
			r.mockHealthChecker.EXPECT().CheckAPIServer(gomock.Any()).Return(nil)
			// UpdateReadinessCondition fails, but should just log the error
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionTrue, healthcheck.ReasonHealthChecksPassed, gomock.Any()).Return(errors.New("update condition failed"))
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.checkHealth(context.Background())
			// Should still succeed even though updating condition failed
			Expect(err).ToNot(HaveOccurred())
		})

		It("should still return error when health check fails even if UpdateReadinessCondition also fails", func() {
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockHealthChecker.EXPECT().CheckInterfaces().Return(errors.New("interface down"))
			// UpdateReadinessCondition also fails
			r.mockHealthChecker.EXPECT().UpdateReadinessCondition(gomock.Any(), corev1.ConditionFalse, healthcheck.ReasonInterfaceCheckFailed, gomock.Any()).Return(errors.New("update condition failed"))

			_, err := r.checkHealth(context.Background())
			// Should still return the original health check error
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("interface down"))
		})
	})

	Context("Reconcile edge cases", func() {
		const sameConfigHash = "same-config"
		It("should reapply a provisioned configuration after reboot when no local config remains", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = sameConfigHash
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			Expect(r.NodeNetworkConfig).To(BeNil())
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, applied *v1alpha1.NodeNetworkConfig) error {
					current := &v1alpha1.NodeNetworkConfig{}
					Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(cfg), current)).To(Succeed())
					Expect(current.Status.ConfigStatus).To(Equal(operator.StatusProvisioning))
					Expect(applied.Spec.ConfigHash).To(Equal(sameConfigHash))
					return nil
				})
			r.setupHealthyHealthCheck()

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(r.NodeNetworkConfig.Status.LastAppliedConfigHash).To(Equal(sameConfigHash))
			Expect(r.NodeNetworkConfig.Status.LastSuccessfulRevision).To(Equal(cfg.Spec.Revision))
			Expect(r.NodeNetworkConfig.Status.LastSuccessfulConfigHash).To(Equal(sameConfigHash))
		})

		It("should return repeated recovery failures for backoff before eventually succeeding", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = sameConfigHash
			cfg.Status.ConfigStatus = operator.StatusInvalid
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
			cfg.Status.LastSuccessfulRevision = cfg.Spec.Revision
			cfg.Status.LastSuccessfulConfigHash = cfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			failures := r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).
				Return(errors.New("vSR unavailable")).Times(3)
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil).After(failures)
			r.setupHealthyHealthCheck()

			for range 3 {
				_, err := r.Reconcile(context.Background())
				Expect(err).To(HaveOccurred())
				Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
				Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
				Expect(cfg.Status.ErrorMessage).To(ContainSubstring("vSR unavailable"))
				Expect(cfg.HasSuccessfulConfig()).To(BeTrue())
				Expect(r.NodeNetworkConfig).To(BeNil())
			}
			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(r.NodeNetworkConfig.HasSuccessfulConfig()).To(BeTrue())
		})

		It("should attempt a same-hash revision after failed recovery without a local config", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = sameConfigHash
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision, cfg.Status.LastSuccessfulRevision = cfg.Spec.Revision, cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash, cfg.Status.LastSuccessfulConfigHash = sameConfigHash, sameConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(errors.New("vSR unavailable"))
			_, err := r.Reconcile(context.Background())
			Expect(err).To(HaveOccurred())
			Expect(r.NodeNetworkConfig).To(BeNil())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusInvalid))
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("1"))

			cfg.Spec.Revision = "2"
			Expect(fakeClient.Update(context.Background(), cfg)).To(Succeed())
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, applied *v1alpha1.NodeNetworkConfig) error {
					Expect(applied.Spec.Revision).To(Equal("2"))
					Expect(applied.Spec.ConfigHash).To(Equal(sameConfigHash))
					return nil
				})
			r.setupHealthyHealthCheck()
			_, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(fakeClient.Get(context.Background(), client.ObjectKeyFromObject(cfg), cfg)).To(Succeed())
			Expect(cfg.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(cfg.Status.LastAppliedRevision).To(Equal("2"))
			Expect(cfg.Status.LastSuccessfulRevision).To(Equal("2"))
			Expect(cfg.Status.LastSuccessfulConfigHash).To(Equal(sameConfigHash))
			Expect(r.NodeNetworkConfig).ToNot(BeNil())
			persisted, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(persisted.Spec.Revision).To(Equal("2"))
		})

		It("should apply changed resolved configuration even when the global revision is unchanged", func() {
			storedCfg := createTestNodeNetworkConfig("1")
			storedCfg.Spec.ConfigHash = "old-config"
			cfg := storedCfg.DeepCopy()
			cfg.Spec.ConfigHash = "new-config"
			cfg.Spec.Layer2s = map[string]v1alpha1.Layer2{"100": {VLAN: 100, MTU: 1500}}
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = storedCfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = storedCfg
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil)
			r.setupHealthyHealthCheck()

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Spec.ConfigHash).To(Equal(cfg.Spec.ConfigHash))
			Expect(r.NodeNetworkConfig.Status.LastAppliedConfigHash).To(Equal(cfg.Spec.ConfigHash))
			persisted, err := ReadNodeNetworkConfig(configPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(persisted.Spec.ConfigHash).To(Equal(cfg.Spec.ConfigHash))
			r.NodeNetworkConfig = persisted
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)
			_, err = r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})

		It("should retry an invalid configuration when its resolved configuration changes", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = "new-config"
			cfg.Status.ConfigStatus = operator.StatusInvalid
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = "old-config"
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil)
			r.setupHealthyHealthCheck()

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Status.ConfigStatus).To(Equal(operator.StatusProvisioned))
			Expect(r.NodeNetworkConfig.Status.LastAppliedConfigHash).To(Equal(cfg.Spec.ConfigHash))
		})

		It("should not retry an invalid configuration with the same configuration hash", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Spec.ConfigHash = sameConfigHash
			cfg.Status.ConfigStatus = operator.StatusInvalid
			cfg.Status.LastAppliedRevision = cfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = cfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig).To(BeNil())
		})

		It("should update provenance without reapplying an identical configuration", func() {
			storedCfg := createTestNodeNetworkConfig("1")
			storedCfg.Spec.ConfigHash = sameConfigHash
			cfg := createTestNodeNetworkConfig("2")
			cfg.Spec.ConfigHash = storedCfg.Spec.ConfigHash
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			cfg.Status.LastAppliedRevision = storedCfg.Spec.Revision
			cfg.Status.LastAppliedConfigHash = storedCfg.Spec.ConfigHash
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = storedCfg
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Spec.Revision).To(Equal(cfg.Spec.Revision))
			Expect(r.NodeNetworkConfig.Status.LastAppliedRevision).To(Equal(cfg.Spec.Revision))
			Expect(r.NodeNetworkConfig.Status.LastSuccessfulRevision).To(Equal(cfg.Spec.Revision))
			Expect(r.NodeNetworkConfig.Status.LastSuccessfulConfigHash).To(Equal(cfg.Spec.ConfigHash))
		})

		It("should adopt a content hash without reapplying an unchanged saved configuration", func() {
			storedCfg := createTestNodeNetworkConfig("1")
			cfg := storedCfg.DeepCopy()
			cfg.Spec.ConfigHash = sameConfigHash
			cfg.Spec.Layer2s = map[string]v1alpha1.Layer2{}
			cfg.Spec.FabricVRFs = map[string]v1alpha1.FabricVRF{}
			cfg.Status.ConfigStatus = operator.StatusProvisioned
			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(cfg).WithStatusSubresource(cfg).Build()
			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = storedCfg
			r.mockHealthChecker.EXPECT().TaintsRemoved().Return(true)

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(r.NodeNetworkConfig.Status.LastAppliedConfigHash).To(Equal(cfg.Spec.ConfigHash))
		})

		It("should skip invalid NodeNetworkConfig with same revision", func() {
			cfg := createTestNodeNetworkConfig("1")
			cfg.Status.ConfigStatus = operator.StatusInvalid
			cfg.Status.LastAppliedRevision = "1"

			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = nil // No stored config

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
			// Should not have called any mocks since it skipped the invalid config
		})

		It("should process new revision even if previous was invalid", func() {
			// Config on API server with new revision
			cfg := createTestNodeNetworkConfig("2")
			cfg.Status.ConfigStatus = operator.StatusInvalid
			cfg.Status.LastAppliedRevision = "1" // Different from current revision

			fakeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(cfg).
				WithStatusSubresource(cfg).
				Build()

			r := newMockReconciler(mockCtrl, fakeClient, configPath, ReconcilerOptions{})
			r.NodeNetworkConfig = nil

			// Should process the config since revision is different
			r.mockApplier.EXPECT().ApplyConfig(gomock.Any(), gomock.Any()).Return(nil)
			r.setupHealthyHealthCheck()

			_, err := r.Reconcile(context.Background())
			Expect(err).ToNot(HaveOccurred())
		})
	})
})
