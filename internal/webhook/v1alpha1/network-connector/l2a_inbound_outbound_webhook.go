/*
Copyright 2022.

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
	"fmt"
	"net"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	nc "github.com/telekom/das-schiff-network-operator/api/v1alpha1/network-connector"
)

var (
	l2alog      = logf.Log.WithName("layer2attachment-resource")
	inboundlog  = logf.Log.WithName("inbound-resource")
	outboundlog = logf.Log.WithName("outbound-resource")
)

// SetupLayer2AttachmentWebhookWithManager registers the Layer2Attachment validating webhook with the manager.
func SetupLayer2AttachmentWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &nc.Layer2Attachment{}).WithValidator(&Layer2AttachmentCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building Layer2Attachment webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-connector-sylvaproject-org-v1alpha1-layer2attachment,mutating=false,failurePolicy=fail,sideEffects=None,groups=network-connector.sylvaproject.org,resources=layer2attachments,verbs=create;update,versions=v1alpha1,name=vlayer2attachment.kb.io,admissionReviewVersions=v1

// Layer2AttachmentCustomValidator validates Layer2Attachment resources.
type Layer2AttachmentCustomValidator struct{}

var _ admission.Validator[*nc.Layer2Attachment] = &Layer2AttachmentCustomValidator{}

func (*Layer2AttachmentCustomValidator) ValidateCreate(_ context.Context, r *nc.Layer2Attachment) (admission.Warnings, error) {
	l2alog.Info("validate create", "name", r.Name)
	return nil, validateLayer2Attachment(r)
}

func (*Layer2AttachmentCustomValidator) ValidateUpdate(_ context.Context, old, r *nc.Layer2Attachment) (admission.Warnings, error) {
	l2alog.Info("validate update", "name", r.Name)
	if err := validateLayer2Attachment(r); err != nil {
		return nil, err
	}
	if old.Spec.InterfaceName != nil && (r.Spec.InterfaceName == nil || *r.Spec.InterfaceName != *old.Spec.InterfaceName) {
		return nil, fmt.Errorf("spec.interfaceName is immutable once set")
	}
	return nil, nil
}

func (*Layer2AttachmentCustomValidator) ValidateDelete(_ context.Context, r *nc.Layer2Attachment) (admission.Warnings, error) {
	l2alog.Info("validate delete", "name", r.Name)
	return nil, nil
}

func validateLayer2Attachment(r *nc.Layer2Attachment) error {
	if r.Spec.NetworkRef == "" {
		return fmt.Errorf("spec.networkRef must not be empty")
	}
	if r.Spec.MTU != nil && (*r.Spec.MTU < 1000 || *r.Spec.MTU > 9000) {
		return fmt.Errorf("spec.mtu must be in range [1000, 9000], got %d", *r.Spec.MTU)
	}
	if r.Spec.InterfaceName != nil && len(*r.Spec.InterfaceName) > 15 {
		return fmt.Errorf("spec.interfaceName must not exceed 15 characters, got %d", len(*r.Spec.InterfaceName))
	}
	return nil
}

// SetupInboundWebhookWithManager registers the Inbound validating webhook with the manager.
func SetupInboundWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &nc.Inbound{}).WithValidator(&InboundCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building Inbound webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-connector-sylvaproject-org-v1alpha1-inbound,mutating=false,failurePolicy=fail,sideEffects=None,groups=network-connector.sylvaproject.org,resources=inbounds,verbs=create;update,versions=v1alpha1,name=vinbound.kb.io,admissionReviewVersions=v1

// InboundCustomValidator validates Inbound resources.
type InboundCustomValidator struct{}

var _ admission.Validator[*nc.Inbound] = &InboundCustomValidator{}

func (*InboundCustomValidator) ValidateCreate(_ context.Context, r *nc.Inbound) (admission.Warnings, error) {
	inboundlog.Info("validate create", "name", r.Name)
	return nil, validateInbound(r)
}

func (*InboundCustomValidator) ValidateUpdate(_ context.Context, _, r *nc.Inbound) (admission.Warnings, error) {
	inboundlog.Info("validate update", "name", r.Name)
	return nil, validateInbound(r)
}

func (*InboundCustomValidator) ValidateDelete(_ context.Context, r *nc.Inbound) (admission.Warnings, error) {
	inboundlog.Info("validate delete", "name", r.Name)
	return nil, nil
}

func validateInbound(r *nc.Inbound) error {
	if r.Spec.NetworkRef == "" {
		return fmt.Errorf("spec.networkRef must not be empty")
	}
	if r.Spec.Count != nil && r.Spec.Addresses != nil {
		return fmt.Errorf("spec.count and spec.addresses are mutually exclusive")
	}
	if r.Spec.Count == nil && r.Spec.Addresses == nil {
		return fmt.Errorf("exactly one of spec.count or spec.addresses must be set")
	}
	if r.Spec.Addresses != nil {
		if err := validateAddressAllocation(r.Spec.Addresses); err != nil {
			return err
		}
	}
	return nil
}

// SetupOutboundWebhookWithManager registers the Outbound validating webhook with the manager.
func SetupOutboundWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &nc.Outbound{}).WithValidator(&OutboundCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building Outbound webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-connector-sylvaproject-org-v1alpha1-outbound,mutating=false,failurePolicy=fail,sideEffects=None,groups=network-connector.sylvaproject.org,resources=outbounds,verbs=create;update,versions=v1alpha1,name=voutbound.kb.io,admissionReviewVersions=v1

// OutboundCustomValidator validates Outbound resources.
type OutboundCustomValidator struct{}

var _ admission.Validator[*nc.Outbound] = &OutboundCustomValidator{}

func (*OutboundCustomValidator) ValidateCreate(_ context.Context, r *nc.Outbound) (admission.Warnings, error) {
	outboundlog.Info("validate create", "name", r.Name)
	return nil, validateOutbound(r)
}

func (*OutboundCustomValidator) ValidateUpdate(_ context.Context, _, r *nc.Outbound) (admission.Warnings, error) {
	outboundlog.Info("validate update", "name", r.Name)
	return nil, validateOutbound(r)
}

func (*OutboundCustomValidator) ValidateDelete(_ context.Context, r *nc.Outbound) (admission.Warnings, error) {
	outboundlog.Info("validate delete", "name", r.Name)
	return nil, nil
}

func validateOutbound(r *nc.Outbound) error {
	if r.Spec.NetworkRef == "" {
		return fmt.Errorf("spec.networkRef must not be empty")
	}
	if r.Spec.Count != nil && r.Spec.Addresses != nil {
		return fmt.Errorf("spec.count and spec.addresses are mutually exclusive")
	}
	if r.Spec.Count == nil && r.Spec.Addresses == nil {
		return fmt.Errorf("exactly one of spec.count or spec.addresses must be set")
	}
	if r.Spec.Addresses != nil {
		if err := validateAddressAllocation(r.Spec.Addresses); err != nil {
			return err
		}
	}
	return nil
}

func validateAddressAllocation(a *nc.AddressAllocation) error {
	for _, v4 := range a.IPv4 {
		ip, _, err := net.ParseCIDR(v4)
		if err != nil {
			return fmt.Errorf("invalid IPv4 CIDR %q: %w", v4, err)
		}
		if ip.To4() == nil {
			return fmt.Errorf("invalid IPv4 CIDR %q: not an IPv4 CIDR", v4)
		}
	}
	for _, v6 := range a.IPv6 {
		ip, _, err := net.ParseCIDR(v6)
		if err != nil {
			return fmt.Errorf("invalid IPv6 CIDR %q: %w", v6, err)
		}
		if ip.To4() != nil {
			return fmt.Errorf("invalid IPv6 CIDR %q: not an IPv6 CIDR", v6)
		}
	}
	return nil
}
