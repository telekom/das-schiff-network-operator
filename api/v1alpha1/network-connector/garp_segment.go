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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AnnotationApprovedGratuitousARPSegment records the Network VLAN and VNI that
// an administrator approved together with a Layer2Attachment's
// spec.acceptGratuitousARP=true opt-in. The workload operator's mutating
// webhook writes it; the intent builder only enables the opt-in while the
// resolved Network still matches it.
const AnnotationApprovedGratuitousARPSegment = "network-connector.sylvaproject.org/approved-gratuitous-arp-segment"

// GratuitousARPSegment is the VLAN/VNI pair of a Network segment. Nil fields
// preserve whether the Network had that field set.
type GratuitousARPSegment struct {
	VLAN *int32 `json:"vlan"`
	VNI  *int32 `json:"vni"`
}

// GratuitousARPApproval is stored as JSON in
// AnnotationApprovedGratuitousARPSegment. A nil Segment records that the
// opt-in was processed while the referenced Network did not exist, so no
// segment was approved and the opt-in stays disabled.
type GratuitousARPApproval struct {
	ApprovalKey string                `json:"approvalKey"`
	Segment     *GratuitousARPSegment `json:"segment"`
}

// GratuitousARPApprovalKey identifies the Layer2Attachment spec fields that
// require a new administrator approval when they change while the opt-in is
// enabled: the referenced Network, node placement, and the opt-in itself.
func GratuitousARPApprovalKey(l2a *Layer2Attachment) string {
	payload := struct {
		NetworkRef          string                `json:"networkRef"`
		NodeSelector        *metav1.LabelSelector `json:"nodeSelector"`
		AcceptGratuitousARP bool                  `json:"acceptGratuitousARP"`
	}{
		NetworkRef:          l2a.Spec.NetworkRef,
		NodeSelector:        l2a.Spec.NodeSelector,
		AcceptGratuitousARP: gratuitousARPRequested(l2a),
	}
	// The payload only contains strings, booleans, and a LabelSelector map;
	// json.Marshal cannot fail for these types.
	data, _ := json.Marshal(payload) //nolint:errchkjson // fixed marshalable payload
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SetGratuitousARPApproval records the segment approved with l2a. A nil net
// records that no Network existed at approval time, leaving the opt-in
// disabled until re-approved.
func SetGratuitousARPApproval(l2a *Layer2Attachment, net *Network) {
	approval := GratuitousARPApproval{
		ApprovalKey: GratuitousARPApprovalKey(l2a),
	}
	if net != nil {
		approval.Segment = &GratuitousARPSegment{
			VLAN: cloneInt32Pointer(net.Spec.VLAN),
			VNI:  cloneInt32Pointer(net.Spec.VNI),
		}
	}
	data, err := json.Marshal(approval)
	if err != nil {
		// The struct only has marshalable fields.
		return
	}
	if l2a.Annotations == nil {
		l2a.Annotations = make(map[string]string)
	}
	l2a.Annotations[AnnotationApprovedGratuitousARPSegment] = string(data)
}

// ClearGratuitousARPApproval removes the approval annotation from l2a.
func ClearGratuitousARPApproval(l2a *Layer2Attachment) {
	delete(l2a.Annotations, AnnotationApprovedGratuitousARPSegment)
}

// CopyGratuitousARPApproval copies the approval annotation from src to dst, or
// clears it on dst when src has none. The mutating webhook uses this so a
// caller cannot forge an approval on updates that do not re-approve the opt-in.
func CopyGratuitousARPApproval(dst, src *Layer2Attachment) {
	value, exists := src.Annotations[AnnotationApprovedGratuitousARPSegment]
	if !exists {
		ClearGratuitousARPApproval(dst)
		return
	}
	if dst.Annotations == nil {
		dst.Annotations = make(map[string]string)
	}
	dst.Annotations[AnnotationApprovedGratuitousARPSegment] = value
}

// GratuitousARPApprovedForNetwork reports whether l2a carries a valid approval
// for the same spec and net still resolves to the approved VLAN and VNI.
func GratuitousARPApprovedForNetwork(l2a *Layer2Attachment, net *Network) bool {
	if net == nil {
		return false
	}
	return GratuitousARPApprovedForNetworkSpec(l2a, &net.Spec)
}

// GratuitousARPApprovedForNetworkSpec reports whether l2a carries a valid
// approval for the same spec and the resolved Network segment still matches
// its approved VLAN and VNI. An absent annotation, a marker without a segment,
// a stale approval key, or a different resolved segment all leave the opt-in
// disabled.
func GratuitousARPApprovedForNetworkSpec(l2a *Layer2Attachment, spec *NetworkSpec) bool {
	if !gratuitousARPRequested(l2a) || spec == nil {
		return false
	}
	raw, ok := l2a.Annotations[AnnotationApprovedGratuitousARPSegment]
	if !ok || raw == "" {
		return false
	}
	var approval GratuitousARPApproval
	if err := json.Unmarshal([]byte(raw), &approval); err != nil {
		return false
	}
	if approval.ApprovalKey != GratuitousARPApprovalKey(l2a) || approval.Segment == nil {
		return false
	}
	return equalInt32Pointer(approval.Segment.VLAN, spec.VLAN) &&
		equalInt32Pointer(approval.Segment.VNI, spec.VNI)
}

func cloneInt32Pointer(value *int32) *int32 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func equalInt32Pointer(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
