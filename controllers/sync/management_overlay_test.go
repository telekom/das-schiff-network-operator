package sync

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

func findKustomize(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("KUSTOMIZE"), filepath.Join("..", "..", "bin", "kustomize")}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	if path, err := exec.LookPath("kustomize"); err == nil {
		return path
	}
	t.Skip("kustomize binary not found; run make kustomize")
	return ""
}

func TestManagementOverlayRendersPolicyNameReferences(t *testing.T) {
	kustomize := findKustomize(t)
	// #nosec G204 -- test runs the pinned kustomize binary with fixed arguments.
	cmd := exec.Command(kustomize, "build", filepath.Join("..", "..", "config", "management"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rendering config/management: %v\n%s", err, out)
	}

	policies := make(map[string]bool)
	var bindings []*unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		obj := &unstructured.Unstructured{}
		err := decoder.Decode(obj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decoding rendered management overlay: %v", err)
		}
		switch obj.GetKind() {
		case "ValidatingAdmissionPolicy":
			policies[obj.GetName()] = true
		case "ValidatingAdmissionPolicyBinding":
			bindings = append(bindings, obj)
		}
	}
	if len(bindings) == 0 {
		t.Fatal("rendered management overlay contains no ValidatingAdmissionPolicyBinding")
	}
	for _, suffix := range []string{"layer2attachment-garp-admin", "network-segment-admin"} {
		found := false
		for name := range policies {
			if strings.HasSuffix(name, suffix) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("rendered management overlay has no ValidatingAdmissionPolicy ending in %q", suffix)
		}
	}
	for _, binding := range bindings {
		policyName, found, err := unstructured.NestedString(binding.Object, "spec", "policyName")
		if err != nil || !found {
			t.Fatalf("binding %s has no spec.policyName: found=%t err=%v", binding.GetName(), found, err)
		}
		if !policies[policyName] {
			t.Errorf("binding %s points to missing policy %q", binding.GetName(), policyName)
		}
	}
}
