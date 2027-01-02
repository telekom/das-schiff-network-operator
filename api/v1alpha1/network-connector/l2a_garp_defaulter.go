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
	"errors"
	"fmt"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// layer2AttachmentGARPDefaulter records the Network VLAN/VNI approved together
// with a gratuitous-ARP opt-in. The annotation is managed by the webhook, not
// by callers: it is recomputed on create, on enabling the opt-in, and when
// nodeSelector changes while enabled (the transitions that require an
// administrator), and copied from the old object on other updates.
type layer2AttachmentGARPDefaulter struct {
	reader client.Reader
}

// Default implements admission.Defaulter.
func (d *layer2AttachmentGARPDefaulter) Default(ctx context.Context, l2a *Layer2Attachment) error {
	if !gratuitousARPRequested(l2a) {
		ClearGratuitousARPApproval(l2a)
		return nil
	}

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("reading admission request for gratuitous ARP approval: %w", err)
	}
	old, err := oldLayer2Attachment(req)
	if err != nil {
		return err
	}

	if old != nil && gratuitousARPRequested(old) &&
		old.Spec.NetworkRef == l2a.Spec.NetworkRef &&
		reflect.DeepEqual(old.Spec.NodeSelector, l2a.Spec.NodeSelector) {
		CopyGratuitousARPApproval(l2a, old)
		return nil
	}

	if d.reader == nil {
		return errors.New("gratuitous ARP approval cannot resolve the referenced Network: webhook reader is not configured")
	}
	net := &Network{}
	err = d.reader.Get(ctx, types.NamespacedName{Namespace: l2a.Namespace, Name: l2a.Spec.NetworkRef}, net)
	if apierrors.IsNotFound(err) {
		// Record that the opt-in was processed while the Network did not
		// exist. No segment is approved, so the builder keeps it disabled.
		SetGratuitousARPApproval(l2a, nil)
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolving Network %q for gratuitous ARP approval: %w", l2a.Spec.NetworkRef, err)
	}
	SetGratuitousARPApproval(l2a, net)
	return nil
}

func oldLayer2Attachment(req admission.Request) (*Layer2Attachment, error) {
	if len(req.OldObject.Raw) == 0 || string(req.OldObject.Raw) == "null" {
		return nil, nil
	}
	old := &Layer2Attachment{}
	if err := json.Unmarshal(req.OldObject.Raw, old); err != nil {
		return nil, fmt.Errorf("decoding old Layer2Attachment for gratuitous ARP approval: %w", err)
	}
	return old, nil
}
