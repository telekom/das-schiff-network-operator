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
	"regexp"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	nc "github.com/telekom/das-schiff-network-operator/api/v1alpha1/network-connector"
	"github.com/telekom/das-schiff-network-operator/pkg/vrfname"
)

var (
	networklog      = logf.Log.WithName("network-resource")
	vrflog          = logf.Log.WithName("vrf-resource")
	routeTargetExpr = regexp.MustCompile(`^\d+:\d+$`)
)

// ---------------------------------------------------------------------------
// Network webhook.
// ---------------------------------------------------------------------------

// SetupNetworkWebhookWithManager registers the Network validating webhook with the manager.
func SetupNetworkWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &nc.Network{}).WithValidator(&NetworkCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building Network webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-connector-sylvaproject-org-v1alpha1-network,mutating=false,failurePolicy=fail,sideEffects=None,groups=network-connector.sylvaproject.org,resources=networks,verbs=create;update,versions=v1alpha1,name=vnetwork.kb.io,admissionReviewVersions=v1

// NetworkCustomValidator validates Network resources.
type NetworkCustomValidator struct{}

var _ admission.Validator[*nc.Network] = &NetworkCustomValidator{}

func (*NetworkCustomValidator) ValidateCreate(_ context.Context, r *nc.Network) (admission.Warnings, error) {
	networklog.Info("validate create", "name", r.Name)
	return nil, validateNetwork(r)
}

func (*NetworkCustomValidator) ValidateUpdate(_ context.Context, _, r *nc.Network) (admission.Warnings, error) {
	networklog.Info("validate update", "name", r.Name)
	return nil, validateNetwork(r)
}

func (*NetworkCustomValidator) ValidateDelete(_ context.Context, r *nc.Network) (admission.Warnings, error) {
	networklog.Info("validate delete", "name", r.Name)
	return nil, nil
}

func validateNetwork(r *nc.Network) error {
	if r.Spec.IPv4 == nil && r.Spec.IPv6 == nil && r.Spec.VLAN == nil {
		return fmt.Errorf("at least one of ipv4, ipv6 or vlan must be set")
	}
	if r.Spec.IPv4 != nil {
		ip, ipNet, err := net.ParseCIDR(r.Spec.IPv4.CIDR)
		if err != nil {
			return fmt.Errorf("invalid ipv4 CIDR %q: %w", r.Spec.IPv4.CIDR, err)
		}
		if ip.To4() == nil {
			return fmt.Errorf("invalid ipv4 CIDR %q: must be an IPv4 CIDR", r.Spec.IPv4.CIDR)
		}
		if !ip.Equal(ipNet.IP) {
			return fmt.Errorf("invalid ipv4 CIDR %q: must be the network address (host bits zero, e.g. %q)",
				r.Spec.IPv4.CIDR, ipNet.String())
		}
	}
	if r.Spec.IPv6 != nil {
		ip, ipNet, err := net.ParseCIDR(r.Spec.IPv6.CIDR)
		if err != nil {
			return fmt.Errorf("invalid ipv6 CIDR %q: %w", r.Spec.IPv6.CIDR, err)
		}
		if ip.To4() != nil {
			return fmt.Errorf("invalid ipv6 CIDR %q: must be an IPv6 CIDR", r.Spec.IPv6.CIDR)
		}
		if !ip.Equal(ipNet.IP) {
			return fmt.Errorf("invalid ipv6 CIDR %q: must be the network address (host bits zero, e.g. %q)",
				r.Spec.IPv6.CIDR, ipNet.String())
		}
	}
	if r.Spec.VNI != nil && *r.Spec.VNI <= 0 {
		return fmt.Errorf("vni must be > 0, got %d", *r.Spec.VNI)
	}
	if r.Spec.VLAN != nil && (*r.Spec.VLAN < 1 || *r.Spec.VLAN > 4094) {
		return fmt.Errorf("vlan must be in range 1-4094, got %d", *r.Spec.VLAN)
	}
	return nil
}

// ---------------------------------------------------------------------------
// VRF webhook.
// ---------------------------------------------------------------------------

// SetupVRFWebhookWithManager registers the VRF validating webhook with the manager.
func SetupVRFWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &nc.VRF{}).WithValidator(&VRFCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building VRF webhook: %w", err)
	}
	return nil
}

//+kubebuilder:webhook:path=/validate-network-connector-sylvaproject-org-v1alpha1-vrf,mutating=false,failurePolicy=fail,sideEffects=None,groups=network-connector.sylvaproject.org,resources=vrfs,verbs=create;update,versions=v1alpha1,name=vvrf.kb.io,admissionReviewVersions=v1

// VRFCustomValidator validates VRF resources.
type VRFCustomValidator struct{}

var _ admission.Validator[*nc.VRF] = &VRFCustomValidator{}

func (*VRFCustomValidator) ValidateCreate(_ context.Context, r *nc.VRF) (admission.Warnings, error) {
	vrflog.Info("validate create", "name", r.Name)
	return nil, validateVRF(r)
}

func (*VRFCustomValidator) ValidateUpdate(_ context.Context, _, r *nc.VRF) (admission.Warnings, error) {
	vrflog.Info("validate update", "name", r.Name)
	return nil, validateVRF(r)
}

func (*VRFCustomValidator) ValidateDelete(_ context.Context, r *nc.VRF) (admission.Warnings, error) {
	vrflog.Info("validate delete", "name", r.Name)
	return nil, nil
}

func validateVRF(r *nc.VRF) error {
	if r.Spec.VRF == "" {
		return fmt.Errorf("spec.vrf must not be empty")
	}
	if !vrfname.CanReduce(r.Spec.VRF) {
		return fmt.Errorf("spec.vrf %q cannot be reduced to fit the %d-character interface-name limit", r.Spec.VRF, vrfname.MaxLen)
	}
	if r.Spec.VNI != nil && *r.Spec.VNI <= 0 {
		return fmt.Errorf("vni must be > 0, got %d", *r.Spec.VNI)
	}
	if r.Spec.RouteTarget != nil && !routeTargetExpr.MatchString(*r.Spec.RouteTarget) {
		return fmt.Errorf("routeTarget %q must match ASN:value format (e.g. 65000:100)", *r.Spec.RouteTarget)
	}
	return nil
}
