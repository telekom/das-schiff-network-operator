package sync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	nc "github.com/telekom/das-schiff-network-operator/api/v1alpha1/network-connector"
)

func garpTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	requireNoTestError(t, clientgoscheme.AddToScheme(scheme), "adding client-go scheme")
	requireNoTestError(t, nc.AddToScheme(scheme), "adding network-connector scheme")
	return scheme
}

func requireNoTestError(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func requireAdminDenial(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "administrator group") {
		t.Fatalf("got %v, want administrator group denial", err)
	}
}

func startGARPTestEnv(t *testing.T) *rest.Config {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set; skipping envtest admission policy test")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{filepath.Join("..", "..", "config", "crd", "bases")},
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting envtest with configured KUBEBUILDER_ASSETS: %v", err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stopping envtest: %v", err)
		}
	})
	return cfg
}

// createGARPPolicy creates the objects of config/management/garp_validation_policy.yaml.
func createGARPPolicy(ctx context.Context, t *testing.T, admin client.Client, scheme *runtime.Scheme) {
	t.Helper()
	policyData, err := os.ReadFile(filepath.Join("..", "..", "config", "management", "garp_validation_policy.yaml"))
	requireNoTestError(t, err, "reading management policy")
	decoder := serializer.NewCodecFactory(scheme).UniversalDeserializer()
	for _, doc := range strings.Split(string(policyData), "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		jsonData, err := yaml.YAMLToJSON([]byte(doc))
		requireNoTestError(t, err, "converting policy manifest")
		obj, gvk, err := decoder.Decode(jsonData, nil, nil)
		requireNoTestError(t, err, "decoding policy manifest")
		u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		requireNoTestError(t, err, "converting policy object")
		manifestObj := &unstructured.Unstructured{Object: u}
		manifestObj.SetGroupVersionKind(*gvk)
		requireNoTestError(t, admin.Create(ctx, manifestObj), "creating policy manifest")
	}
}

func createGARPEditor(t *testing.T, ctx context.Context, cfg *rest.Config, admin client.Client, scheme *runtime.Scheme) client.Client {
	t.Helper()
	requireNoTestError(t, client.IgnoreAlreadyExists(admin.Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
	})), "creating default namespace")
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "intent-editor", Namespace: "default"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{nc.GroupVersion.Group},
			Resources: []string{"layer2attachments", "networks"},
			Verbs:     []string{"create", "update"},
		}},
	}
	requireNoTestError(t, admin.Create(ctx, role), "creating editor role")
	binding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "intent-editor", Namespace: "default"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "intent-editor"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "team-editors", APIGroup: rbacv1.GroupName}},
	}
	requireNoTestError(t, admin.Create(ctx, binding), "creating editor binding")
	editorCfg := rest.CopyConfig(cfg)
	editorCfg.Impersonate = rest.ImpersonationConfig{
		UserName: "editor",
		Groups:   []string{"team-editors"},
	}
	editor, err := client.New(editorCfg, client.Options{Scheme: scheme})
	requireNoTestError(t, err, "creating impersonated editor client")
	return editor
}

func TestManagementGARPPolicyEnforcesAdminGroup(t *testing.T) {
	ctx := context.Background()
	cfg := startGARPTestEnv(t)
	scheme := garpTestScheme(t)
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	requireNoTestError(t, err, "creating admin client")
	createGARPPolicy(ctx, t, admin, scheme)
	editor := createGARPEditor(t, ctx, cfg, admin, scheme)

	t.Run("Layer2Attachment opt-in", func(t *testing.T) {
		assertLayer2AttachmentGARPPolicy(ctx, t, admin, editor)
	})
	t.Run("Network segment change", func(t *testing.T) {
		assertNetworkSegmentPolicy(ctx, t, admin, editor)
	})
}

func assertLayer2AttachmentGARPPolicy(ctx context.Context, t *testing.T, admin, editor client.Client) {
	t.Helper()
	accept := true
	plain := &nc.Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor-plain", Namespace: "default"},
		Spec:       nc.Layer2AttachmentSpec{NetworkRef: "net-1"},
	}
	requireNoTestError(t, editor.Create(ctx, plain), "editor create without opt-in")

	optIn := &nc.Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor-opt-in", Namespace: "default"},
		Spec: nc.Layer2AttachmentSpec{
			NetworkRef:          "net-1",
			AcceptGratuitousARP: &accept,
			NodeSelector:        &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-a"}},
		},
	}
	requireAdminDenial(t, editor.Create(ctx, optIn))

	adminOptIn := optIn.DeepCopy()
	adminOptIn.Name = "l2a-admin-opt-in"
	requireNoTestError(t, admin.Create(ctx, adminOptIn), "admin create with opt-in")

	selectorChange := adminOptIn.DeepCopy()
	selectorChange.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-b"}}
	requireAdminDenial(t, editor.Update(ctx, selectorChange))
	requireNoTestError(t, admin.Update(ctx, selectorChange), "admin selector change")

	current := &nc.Layer2Attachment{}
	requireNoTestError(t, admin.Get(ctx, client.ObjectKeyFromObject(adminOptIn), current), "admin get attachment")
	mtu := int32(1500)
	current.Spec.MTU = &mtu
	requireNoTestError(t, editor.Update(ctx, current), "editor unrelated update")

	current = &nc.Layer2Attachment{}
	requireNoTestError(t, admin.Get(ctx, client.ObjectKeyFromObject(adminOptIn), current), "admin get attachment")
	disable := false
	current.Spec.AcceptGratuitousARP = &disable
	current.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-c"}}
	requireNoTestError(t, editor.Update(ctx, current), "editor disabling opt-in with selector change")
}

func assertNetworkSegmentPolicy(ctx context.Context, t *testing.T, admin, editor client.Client) {
	t.Helper()
	vlan, vni := int32(100), int32(1000)
	network := &nc.Network{
		ObjectMeta: metav1.ObjectMeta{Name: "net-segment-policy", Namespace: "default"},
		Spec: nc.NetworkSpec{
			IPv4: &nc.IPNetwork{CIDR: "10.10.0.0/24"},
			VLAN: &vlan,
			VNI:  &vni,
		},
	}
	requireNoTestError(t, editor.Create(ctx, network), "editor create network")

	vlanChange := network.DeepCopy()
	changedVLAN := int32(200)
	vlanChange.Spec.VLAN = &changedVLAN
	requireAdminDenial(t, editor.Update(ctx, vlanChange))
	requireNoTestError(t, admin.Update(ctx, vlanChange), "admin VLAN change")

	current := &nc.Network{}
	requireNoTestError(t, admin.Get(ctx, client.ObjectKeyFromObject(network), current), "admin get network")
	vniChange := current.DeepCopy()
	changedVNI := int32(2000)
	vniChange.Spec.VNI = &changedVNI
	requireAdminDenial(t, editor.Update(ctx, vniChange))

	cidrChange := current.DeepCopy()
	cidrChange.Spec.IPv4 = &nc.IPNetwork{CIDR: "10.10.1.0/24"}
	requireNoTestError(t, editor.Update(ctx, cidrChange), "editor update without segment change")
}
