/*
Copyright 2026.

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

package v1alpha1

import (
	"context"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/telekom/das-schiff-network-operator/api/internal/garpauth"
)

func legacyGARPAdmissionContext(groups ...string) context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{Username: "user", Groups: groups},
		},
	})
}

func newLegacyGARPConfig(accept bool) *Layer2NetworkConfiguration {
	return &Layer2NetworkConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "l2"},
		Spec: Layer2NetworkConfigurationSpec{
			ID:                  100,
			VNI:                 1000,
			MTU:                 1500,
			AcceptGratuitousARP: accept,
			NodeSelector:        &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-a"}},
		},
	}
}

func TestLayer2NetworkConfigurationGARPRequiresAdminOnCreate(t *testing.T) {
	garpauth.SetAdminGroups([]string{"cluster-network-admins"})
	t.Cleanup(func() { garpauth.SetAdminGroups([]string{garpauth.DefaultAdminGroup}) })

	plain := newLegacyGARPConfig(false)
	if _, err := plain.ValidateCreate(context.Background(), plain); err != nil {
		t.Fatalf("create without opt-in should be allowed: %v", err)
	}
	optIn := newLegacyGARPConfig(true)
	if _, err := optIn.ValidateCreate(legacyGARPAdmissionContext("team-editors"), optIn); err == nil {
		t.Fatal("expected non-admin create with acceptGratuitousARP=true to be rejected")
	}
	if _, err := optIn.ValidateCreate(legacyGARPAdmissionContext("cluster-network-admins"), optIn); err != nil {
		t.Fatalf("admin create with acceptGratuitousARP=true failed: %v", err)
	}
}

func TestLayer2NetworkConfigurationGARPRequiresAdminOnPlacementOrSegmentChange(t *testing.T) {
	garpauth.SetAdminGroups([]string{"cluster-network-admins"})
	t.Cleanup(func() { garpauth.SetAdminGroups([]string{garpauth.DefaultAdminGroup}) })

	old := newLegacyGARPConfig(true)
	for name, mutate := range map[string]func(*Layer2NetworkConfiguration){
		"enable": func(r *Layer2NetworkConfiguration) { r.Spec.AcceptGratuitousARP = true },
		"placement": func(r *Layer2NetworkConfiguration) {
			r.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-b"}}
		},
		"vlan": func(r *Layer2NetworkConfiguration) { r.Spec.ID = 200 },
		"vni":  func(r *Layer2NetworkConfiguration) { r.Spec.VNI = 2000 },
	} {
		t.Run(name, func(t *testing.T) {
			next := old.DeepCopy()
			oldForCase := old.DeepCopy()
			if name == "enable" {
				oldForCase.Spec.AcceptGratuitousARP = false
			}
			mutate(next)
			if _, err := next.ValidateUpdate(legacyGARPAdmissionContext("team-editors"), oldForCase, next); err == nil {
				t.Fatal("expected non-admin update to be rejected")
			}
			if _, err := next.ValidateUpdate(legacyGARPAdmissionContext("cluster-network-admins"), oldForCase, next); err != nil {
				t.Fatalf("admin update failed: %v", err)
			}
		})
	}

	unrelated := old.DeepCopy()
	unrelated.Spec.MTU = 9000
	if _, err := unrelated.ValidateUpdate(legacyGARPAdmissionContext("team-editors"), old, unrelated); err != nil {
		t.Fatalf("unrelated update with unchanged opt-in should be allowed: %v", err)
	}

	disabled := old.DeepCopy()
	disabled.Spec.AcceptGratuitousARP = false
	disabled.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-c"}}
	if _, err := disabled.ValidateUpdate(legacyGARPAdmissionContext("team-editors"), old, disabled); err != nil {
		t.Fatalf("disabling opt-in with a placement change should be allowed: %v", err)
	}
}
