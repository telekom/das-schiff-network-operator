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
	"fmt"
	"reflect"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/telekom/das-schiff-network-operator/api/internal/garpauth"
)

var l2nclog = logf.Log.WithName("layer2networkconfiguration-resource")

// SetupWebhookWithManager registers the Layer2NetworkConfiguration webhook with the controller manager.
func (r *Layer2NetworkConfiguration) SetupWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, r).WithValidator(r).Complete(); err != nil {
		return fmt.Errorf("error building Layer2NetworkConfiguration webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-t-caas-telekom-com-v1alpha1-layer2networkconfiguration,mutating=false,failurePolicy=fail,sideEffects=None,groups=network.t-caas.telekom.com,resources=layer2networkconfigurations,verbs=create;update,versions=v1alpha1,name=vlayer2networkconfiguration.kb.io,admissionReviewVersions=v1

var _ admission.Validator[*Layer2NetworkConfiguration] = &Layer2NetworkConfiguration{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type.
func (*Layer2NetworkConfiguration) ValidateCreate(ctx context.Context, r *Layer2NetworkConfiguration) (admission.Warnings, error) {
	l2nclog.Info("validate create", "name", r.Name)
	if r.Spec.AcceptGratuitousARP {
		if err := garpauth.Authorize(ctx, "spec.acceptGratuitousARP"); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type.
func (*Layer2NetworkConfiguration) ValidateUpdate(ctx context.Context, old, r *Layer2NetworkConfiguration) (admission.Warnings, error) {
	l2nclog.Info("validate update", "name", r.Name)
	if !r.Spec.AcceptGratuitousARP {
		return nil, nil
	}
	identityChanged := old.Spec.ID != r.Spec.ID || old.Spec.VNI != r.Spec.VNI
	placementChanged := !reflect.DeepEqual(old.Spec.NodeSelector, r.Spec.NodeSelector)
	if !old.Spec.AcceptGratuitousARP || identityChanged || placementChanged {
		if err := garpauth.Authorize(ctx, "spec.acceptGratuitousARP"); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type.
func (*Layer2NetworkConfiguration) ValidateDelete(_ context.Context, r *Layer2NetworkConfiguration) (admission.Warnings, error) {
	l2nclog.Info("validate delete", "name", r.Name)
	return nil, nil
}
