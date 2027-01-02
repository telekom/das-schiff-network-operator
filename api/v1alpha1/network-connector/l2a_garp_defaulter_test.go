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

package networkconnector

import (
	"context"
	"encoding/json"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func newGARPDefaulterClient(t *testing.T, objs ...runtime.Object) *layer2AttachmentGARPDefaulter {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatalf("adding scheme: %v", err)
	}
	return &layer2AttachmentGARPDefaulter{
		reader: fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build(),
	}
}

func defaulterContext(t *testing.T, old *Layer2Attachment) context.Context {
	t.Helper()
	req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{}}
	if old != nil {
		raw, err := json.Marshal(old)
		if err != nil {
			t.Fatalf("marshalling old object: %v", err)
		}
		req.OldObject.Raw = raw
	}
	return admission.NewContextWithRequest(context.Background(), req)
}

func garpNetwork(name string, vlan, vni *int32) *Network {
	return &Network{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       NetworkSpec{VLAN: vlan, VNI: vni},
	}
}

func garpAttachment() *Layer2Attachment {
	accept := true
	return &Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a", Namespace: "default"},
		Spec:       Layer2AttachmentSpec{NetworkRef: "net-1", AcceptGratuitousARP: &accept},
	}
}

func TestLayer2AttachmentGARPDefaulterRecordsApprovedSegmentOnCreate(t *testing.T) {
	net := garpNetwork("net-1", int32Ptr(501), int32Ptr(4000002))
	d := newGARPDefaulterClient(t, net)
	l2a := garpAttachment()

	if err := d.Default(defaulterContext(t, nil), l2a); err != nil {
		t.Fatalf("defaulting failed: %v", err)
	}
	if !GratuitousARPApprovedForNetwork(l2a, net) {
		t.Fatal("expected the current Network segment to be approved")
	}
	if GratuitousARPApprovedForNetwork(l2a, garpNetwork("net-1", int32Ptr(502), int32Ptr(4000002))) {
		t.Fatal("expected a different VLAN not to match the recorded approval")
	}
}

func TestLayer2AttachmentGARPDefaulterRecordsNoSegmentWhenNetworkMissing(t *testing.T) {
	d := newGARPDefaulterClient(t)
	l2a := garpAttachment()

	if err := d.Default(defaulterContext(t, nil), l2a); err != nil {
		t.Fatalf("defaulting failed: %v", err)
	}
	raw, ok := l2a.Annotations[AnnotationApprovedGratuitousARPSegment]
	if !ok || raw == "" {
		t.Fatal("expected approval marker to record that no Network existed")
	}
	var approval GratuitousARPApproval
	if err := json.Unmarshal([]byte(raw), &approval); err != nil {
		t.Fatalf("decoding approval: %v", err)
	}
	if approval.Segment != nil {
		t.Fatalf("expected no approved segment, got %+v", approval.Segment)
	}
	net := garpNetwork("net-1", int32Ptr(501), int32Ptr(4000002))
	if GratuitousARPApprovedForNetwork(l2a, net) {
		t.Fatal("opt-in must stay disabled after the Network appears")
	}
}

func TestLayer2AttachmentGARPDefaulterPreservesApprovalOnUnrelatedUpdate(t *testing.T) {
	net := garpNetwork("net-1", int32Ptr(501), int32Ptr(4000002))
	d := newGARPDefaulterClient(t, net)
	old := garpAttachment()
	SetGratuitousARPApproval(old, net)
	oldApproval := old.Annotations[AnnotationApprovedGratuitousARPSegment]

	updated := old.DeepCopy()
	updated.Spec.MTU = int32Ptr(1500)
	forged := garpNetwork("net-1", int32Ptr(999), int32Ptr(9999))
	SetGratuitousARPApproval(updated, forged)

	if err := d.Default(defaulterContext(t, old), updated); err != nil {
		t.Fatalf("defaulting failed: %v", err)
	}
	if got := updated.Annotations[AnnotationApprovedGratuitousARPSegment]; got != oldApproval {
		t.Fatalf("approval annotation changed to %q, want old %q", got, oldApproval)
	}
	if !GratuitousARPApprovedForNetwork(updated, net) {
		t.Fatal("expected old approval to be preserved")
	}
}

func TestLayer2AttachmentGARPDefaulterRefreshesApprovalOnEnableAndSelectorChange(t *testing.T) {
	net := garpNetwork("net-1", int32Ptr(501), int32Ptr(4000002))
	d := newGARPDefaulterClient(t, net)

	reject := false
	old := &Layer2Attachment{
		ObjectMeta: metav1.ObjectMeta{Name: "l2a", Namespace: "default"},
		Spec:       Layer2AttachmentSpec{NetworkRef: "net-1", AcceptGratuitousARP: &reject},
	}
	enabled := garpAttachment()
	if err := d.Default(defaulterContext(t, old), enabled); err != nil {
		t.Fatalf("defaulting enable failed: %v", err)
	}
	if !GratuitousARPApprovedForNetwork(enabled, net) {
		t.Fatal("expected enabling the opt-in to record the current segment")
	}

	moved := enabled.DeepCopy()
	moved.Spec.NodeSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"role": "worker-a"}}
	if err := d.Default(defaulterContext(t, enabled), moved); err != nil {
		t.Fatalf("defaulting selector change failed: %v", err)
	}
	if !GratuitousARPApprovedForNetwork(moved, net) {
		t.Fatal("expected selector change to re-record the current segment")
	}
}

func TestLayer2AttachmentGARPDefaulterClearsApprovalWhenDisabled(t *testing.T) {
	net := garpNetwork("net-1", int32Ptr(501), int32Ptr(4000002))
	d := newGARPDefaulterClient(t, net)
	old := garpAttachment()
	SetGratuitousARPApproval(old, net)

	reject := false
	disabled := garpAttachment()
	disabled.Spec.AcceptGratuitousARP = &reject
	if err := d.Default(defaulterContext(t, old), disabled); err != nil {
		t.Fatalf("defaulting disable failed: %v", err)
	}
	if _, ok := disabled.Annotations[AnnotationApprovedGratuitousARPSegment]; ok {
		t.Fatal("expected disabling the opt-in to clear the approval annotation")
	}
}
