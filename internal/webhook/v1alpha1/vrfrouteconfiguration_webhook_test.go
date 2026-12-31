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
	"testing"

	networkv1alpha1 "github.com/telekom/das-schiff-network-operator/api/v1alpha1"
)

func intPtr(i int) *int {
	return &i
}

func strPtr(s string) *string {
	return &s
}

func TestValidateItems(t *testing.T) {
	tests := []struct {
		name    string
		spec    networkv1alpha1.VRFRouteConfigurationSpec
		wantErr bool
	}{
		{
			name:    "neither community nor communities set",
			spec:    networkv1alpha1.VRFRouteConfigurationSpec{},
			wantErr: false,
		},
		{
			name:    "only deprecated community set",
			spec:    networkv1alpha1.VRFRouteConfigurationSpec{Community: strPtr("65000:1")},
			wantErr: false,
		},
		{
			name:    "only communities set",
			spec:    networkv1alpha1.VRFRouteConfigurationSpec{Communities: []string{"65000:1", "65000:2"}},
			wantErr: false,
		},
		{
			name: "both community and communities set is rejected",
			spec: networkv1alpha1.VRFRouteConfigurationSpec{
				Community:   strPtr("65000:1"),
				Communities: []string{"65000:2"},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &networkv1alpha1.VRFRouteConfiguration{Spec: tt.spec}
			err := validateItems(r)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateItems() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFindDuplicates(t *testing.T) {
	tests := []struct {
		name     string
		items    []networkv1alpha1.VrfRouteConfigurationPrefixItem
		wantDups int
	}{
		{
			name:     "no items",
			items:    []networkv1alpha1.VrfRouteConfigurationPrefixItem{},
			wantDups: 0,
		},
		{
			name: "no duplicates - different CIDRs",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "10.0.0.0/8", Action: "permit"},
				{CIDR: "172.16.0.0/12", Action: "permit"},
			},
			wantDups: 0,
		},
		{
			name: "exact duplicates",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "10.0.0.0/8", Action: "permit"},
				{CIDR: "10.0.0.0/8", Action: "permit"},
			},
			wantDups: 1,
		},
		{
			name: "same CIDR different action - not duplicates",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "::/0", Action: "deny"},
				{CIDR: "::/0", Action: "permit", GE: intPtr(44), LE: intPtr(128)},
			},
			wantDups: 0,
		},
		{
			name: "same CIDR and action but different ge/le - not duplicates",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "10.0.0.0/8", Action: "permit", LE: intPtr(32)},
				{CIDR: "10.0.0.0/8", Action: "permit", GE: intPtr(16), LE: intPtr(24)},
			},
			wantDups: 0,
		},
		{
			name: "issue 154 - deny default route + permit with ge/le",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "::/0", Action: "deny"},
				{CIDR: "10.0.0.0/16", Action: "permit", LE: intPtr(32)},
				{CIDR: "::/0", Action: "permit", GE: intPtr(44), LE: intPtr(128)},
			},
			wantDups: 0,
		},
		{
			name: "true duplicates with ge/le",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "::/0", Action: "permit", GE: intPtr(44), LE: intPtr(128)},
				{CIDR: "::/0", Action: "permit", GE: intPtr(44), LE: intPtr(128)},
			},
			wantDups: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dups := findDuplicates(tt.items)
			if len(dups) != tt.wantDups {
				t.Errorf("findDuplicates() returned %d duplicates %v, want %d", len(dups), dups, tt.wantDups)
			}
		})
	}
}

func TestValidateItemList(t *testing.T) {
	tests := []struct {
		name    string
		items   []networkv1alpha1.VrfRouteConfigurationPrefixItem
		wantErr bool
	}{
		{
			name:    "empty list is valid",
			items:   []networkv1alpha1.VrfRouteConfigurationPrefixItem{},
			wantErr: false,
		},
		{
			name: "issue 154 scenario - same CIDR with different action/ge/le is valid",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "::/0", Action: "deny", Seq: 1},
				{CIDR: "10.0.0.0/16", Action: "permit", LE: intPtr(32), Seq: 2},
				{CIDR: "::/0", Action: "permit", GE: intPtr(44), LE: intPtr(128), Seq: 3},
			},
			wantErr: false,
		},
		{
			name: "exact duplicate entries are rejected",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "::/0", Action: "deny", Seq: 1},
				{CIDR: "::/0", Action: "deny", Seq: 2},
			},
			wantErr: true,
		},
		{
			name: "duplicate seq is rejected",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "10.0.0.0/8", Action: "permit", Seq: 1},
				{CIDR: "172.16.0.0/12", Action: "permit", Seq: 1},
			},
			wantErr: true,
		},
		{
			name: "invalid CIDR is rejected",
			items: []networkv1alpha1.VrfRouteConfigurationPrefixItem{
				{CIDR: "not-a-cidr", Action: "permit", Seq: 1},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateItemList(tt.items)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateItemList() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
