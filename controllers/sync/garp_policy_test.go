package sync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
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
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := nc.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// createGARPPolicy creates the objects of config/management/garp_validation_policy.yaml.
func createGARPPolicy(ctx context.Context, t *testing.T, admin client.Client, scheme *runtime.Scheme) {
	t.Helper()
	policyData, err := os.ReadFile(filepath.Join("..", "..", "config", "management", "garp_validation_policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	decoder := serializer.NewCodecFactory(scheme).UniversalDeserializer()
	for _, doc := range strings.Split(string(policyData), "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		jsonData, err := yaml.YAMLToJSON([]byte(doc))
		if err != nil {
			t.Fatalf("converting policy manifest: %v", err)
		}
		obj, gvk, err := decoder.Decode(jsonData, nil, nil)
		if err != nil {
			t.Fatalf("decoding policy manifest: %v", err)
		}
		u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		if err != nil {
			t.Fatal(err)
		}
		manifestObj := &unstructured.Unstructured{Object: u}
		manifestObj.SetGroupVersionKind(*gvk)
		if err := admin.Create(ctx, manifestObj); err != nil {
			t.Fatalf("creating %s/%s: %v", gvk.Kind, manifestObj.GetName(), err)
		}
	}
}

func TestManagementGARPPolicyEnforcesAdminGroup(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set; skipping envtest admission policy test")
	}
	ctx := context.Background()

	env := &envtest.Environment{
		CRDDirectoryPaths: []string{filepath.Join("..", "..", "config", "crd", "bases")},
	}
	cfg, err := env.Start()
	if err != nil {
		t.Skipf("envtest unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stopping envtest: %v", err)
		}
	})

	scheme := garpTestScheme(t)
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}

	createGARPPolicy(ctx, t, admin, scheme)

	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("creating default namespace: %v", err)
	}
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor", Namespace: "default"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{nc.GroupVersion.Group},
			Resources: []string{"layer2attachments"},
			Verbs:     []string{"create", "update"},
		}},
	}
	if err := admin.Create(ctx, role); err != nil {
		t.Fatalf("creating editor role: %v", err)
	}
	binding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor", Namespace: "default"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "l2a-editor"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "team-editors", APIGroup: rbacv1.GroupName}},
	}
	if err := admin.Create(ctx, binding); err != nil {
		t.Fatalf("creating editor binding: %v", err)
	}

	editorCfg := rest.CopyConfig(cfg)
	editorCfg.Impersonate = rest.ImpersonationConfig{
		UserName: "editor",
		Groups:   []string{"team-editors"},
	}
	editor, err := client.New(editorCfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}

	accept := true
	plain := &nc.Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor-plain", Namespace: "default"},
		Spec:       nc.Layer2AttachmentSpec{NetworkRef: "net-1"},
	}
	if err := editor.Create(ctx, plain); err != nil {
		t.Fatalf("editor create without the opt-in should be allowed: %v", err)
	}

	optIn := &nc.Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a-editor-opt-in", Namespace: "default"},
		Spec: nc.Layer2AttachmentSpec{
			NetworkRef:          "net-1",
			AcceptGratuitousARP: &accept,
			NodeSelector:        &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-a"}},
		},
	}
	if err := editor.Create(ctx, optIn); err == nil || !strings.Contains(err.Error(), "administrator group") {
		t.Fatalf("editor create with acceptGratuitousARP=true: got %v, want denial", err)
	}

	adminOptIn := optIn.DeepCopy()
	adminOptIn.Name = "l2a-admin-opt-in"
	if err := admin.Create(ctx, adminOptIn); err != nil {
		t.Fatalf("admin create with acceptGratuitousARP=true failed: %v", err)
	}

	selectorChange := adminOptIn.DeepCopy()
	selectorChange.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-b"}}
	if err := editor.Update(ctx, selectorChange); err == nil || !strings.Contains(err.Error(), "administrator group") {
		t.Fatalf("editor selector change on opted-in attachment: got %v, want denial", err)
	}
	if err := admin.Update(ctx, selectorChange); err != nil {
		t.Fatalf("admin selector change on opted-in attachment failed: %v", err)
	}

	current := &nc.Layer2Attachment{}
	if err := admin.Get(ctx, types.NamespacedName{Namespace: "default", Name: "l2a-admin-opt-in"}, current); err != nil {
		t.Fatal(err)
	}
	mtu := int32(1500)
	current.Spec.MTU = &mtu
	if err := editor.Update(ctx, current); err != nil {
		t.Fatalf("editor unrelated update on opted-in attachment should be allowed: %v", err)
	}

	if err := admin.Get(ctx, types.NamespacedName{Namespace: "default", Name: "l2a-admin-opt-in"}, current); err != nil {
		t.Fatal(err)
	}
	disable := false
	current.Spec.AcceptGratuitousARP = &disable
	current.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-c"}}
	if err := editor.Update(ctx, current); err != nil {
		t.Fatalf("editor disabling the opt-in together with a selector change should be allowed: %v", err)
	}
}
