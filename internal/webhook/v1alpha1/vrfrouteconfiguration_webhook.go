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

package v1alpha1

import (
	"context"
	"fmt"
	"net"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	networkv1alpha1 "github.com/telekom/das-schiff-network-operator/api/v1alpha1"
)

const geLen = 8

// log is for logging in this package.
var vrfrouteconfigurationlog = logf.Log.WithName("vrfrouteconfiguration-resource")

// SetupVRFRouteConfigurationWebhookWithManager registers the VRFRouteConfiguration validating webhook with the manager.
func SetupVRFRouteConfigurationWebhookWithManager(mgr ctrl.Manager) error {
	if err := builder.WebhookManagedBy(mgr, &networkv1alpha1.VRFRouteConfiguration{}).WithValidator(&VRFRouteConfigurationCustomValidator{}).Complete(); err != nil {
		return fmt.Errorf("error building webhook: %w", err)
	}
	return nil
}

// VRFRouteConfiguration webhook validates create and update operations.
// Delete validation is not registered; ValidateDelete is a no-op until verbs include delete.

// TODO(user): change verbs to "verbs=create;update;delete" if you want to enable deletion validation.
//+kubebuilder:webhook:path=/validate-network-t-caas-telekom-com-v1alpha1-vrfrouteconfiguration,mutating=false,failurePolicy=fail,sideEffects=None,groups=network.t-caas.telekom.com,resources=vrfrouteconfigurations,verbs=create;update,versions=v1alpha1,name=vvrfrouteconfiguration.kb.io,admissionReviewVersions=v1

// VRFRouteConfigurationCustomValidator validates VRFRouteConfiguration resources.
type VRFRouteConfigurationCustomValidator struct{}

var _ admission.Validator[*networkv1alpha1.VRFRouteConfiguration] = &VRFRouteConfigurationCustomValidator{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type.
func (*VRFRouteConfigurationCustomValidator) ValidateCreate(_ context.Context, r *networkv1alpha1.VRFRouteConfiguration) (admission.Warnings, error) {
	vrfrouteconfigurationlog.Info("validate create", "name", r.Name)

	err := validateItems(r)
	if err != nil {
		return nil, err
	}

	return nil, nil
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type.
func (*VRFRouteConfigurationCustomValidator) ValidateUpdate(_ context.Context, _, r *networkv1alpha1.VRFRouteConfiguration) (admission.Warnings, error) {
	vrfrouteconfigurationlog.Info("validate update", "name", r.Name)

	err := validateItems(r)
	if err != nil {
		return nil, err
	}

	return nil, nil
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type.
func (*VRFRouteConfigurationCustomValidator) ValidateDelete(_ context.Context, r *networkv1alpha1.VRFRouteConfiguration) (admission.Warnings, error) {
	vrfrouteconfigurationlog.Info("validate delete", "name", r.Name)

	// Deletion validation is intentionally permissive; no constraints are enforced on delete.
	return nil, nil
}

func validateItems(r *networkv1alpha1.VRFRouteConfiguration) error {
	//nolint:staticcheck // SA1019: the webhook rejects the deprecated field combined with its replacement
	if r.Spec.Community != nil && len(r.Spec.Communities) > 0 {
		return fmt.Errorf("only one of 'community' (deprecated) or 'communities' may be set")
	}
	err := validateItemList(r.Spec.Export)
	if err != nil {
		return err
	}
	err = validateItemList(r.Spec.Import)
	if err != nil {
		return err
	}
	for _, item := range r.Spec.Aggregate {
		_, _, err := net.ParseCIDR(item)
		if err != nil {
			return fmt.Errorf("error parsing CIDR %s: %w", item, err)
		}
	}
	return nil
}

func findDuplicates(items []networkv1alpha1.VrfRouteConfigurationPrefixItem) []string {
	counter := map[string]int{}
	for _, item := range items {
		// Build a composite key from all fields that distinguish prefix-list entries.
		// The same CIDR may appear multiple times with different action/ge/le values
		// (e.g. ::/0 deny + ::/0 permit ge:44 le:128).
		key := item.CIDR + "|" + item.Action
		if item.GE != nil {
			key += fmt.Sprintf("|ge:%d", *item.GE)
		}
		if item.LE != nil {
			key += fmt.Sprintf("|le:%d", *item.LE)
		}
		counter[key]++
	}

	duplicates := []string{}
	for key, value := range counter {
		if value > 1 {
			duplicates = append(duplicates, key)
		}
	}

	return duplicates
}

func validateItemList(items []networkv1alpha1.VrfRouteConfigurationPrefixItem) error {
	duplicates := findDuplicates(items)
	if len(duplicates) > 0 {
		return fmt.Errorf("there are duplicated items in the VrfRouteConfiguration: %v", duplicates)
	}

	usedPriorities := map[int]struct{}{}
	for i, item := range items {
		seq := i + 1
		if item.Seq > 0 {
			seq = item.Seq
		}
		if _, inuse := usedPriorities[seq]; inuse {
			return fmt.Errorf("seq %d of list item index %d is already in use", seq, i)
		}

		err := validateItem(item)
		if err != nil {
			return fmt.Errorf("error validating configuration item: %w", err)
		}

		usedPriorities[seq] = struct{}{}
	}
	return nil
}

func validateItem(item networkv1alpha1.VrfRouteConfigurationPrefixItem) error {
	ip, network, err := net.ParseCIDR(item.CIDR)
	if err != nil {
		return fmt.Errorf("error parsing CIDR %s: %w", item.CIDR, err)
	}

	if !network.IP.Equal(ip) {
		return fmt.Errorf("CIDR %s is invalid, CIDR for this network should be %s", item.CIDR, network.String())
	}

	if ip.To4() != nil {
		ip = ip.To4()
	}
	if item.GE != nil {
		ge := *item.GE
		if ge < 0 || ge > len(ip)*geLen {
			return fmt.Errorf("ge for IPv4 addresses must be in range of 0-%d", len(ip)*geLen)
		}
	}
	if item.LE != nil {
		le := *item.LE
		if le < 0 || le > len(ip)*geLen {
			return fmt.Errorf("le for IPv4 addresses must be in range of 0-%d", len(ip)*geLen)
		}
	}
	return nil
}
