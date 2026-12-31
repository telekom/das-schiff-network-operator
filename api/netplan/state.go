/*
Copyright 2024.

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

// Package netplan contains the netplan state data types embedded in the
// NodeNetplanConfig API. Behaviour that is not needed to (de)serialize these
// types lives in the operator's pkg/network/netplan package.
package netplan

import (
	"fmt"
	"reflect"

	"github.com/cnf/structhash"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"
)

type RawDevice []byte

// +kubebuilder:object:generate=true
// +kubebuilder:validation:XPreserveUnknownFields
type Device struct {
	Raw RawDevice `json:"-"`
}

// +kubebuilder:object:generate=true
type State struct {
	Network NetworkState `json:"network"`
}

// +kubebuilder:object:generate=true
type NetworkState struct {
	Version   int               `json:"version,omitempty"`
	Ethernets map[string]Device `json:"ethernets,omitempty"`
	Modems    map[string]Device `json:"modems,omitempty"`
	Wifis     map[string]Device `json:"wifis,omitempty"`
	Bridges   map[string]Device `json:"bridges,omitempty"`
	Bonds     map[string]Device `json:"bonds,omitempty"`
	Tunnels   map[string]Device `json:"tunnels,omitempty"`
	VLans     map[string]Device `json:"vlans,omitempty"`
	VRFs      map[string]Device `json:"vrfs,omitempty"`
	Dummies   map[string]Device `json:"dummy-devices,omitempty"`
}

func (s *State) Clone() State {
	var result State
	_ = yaml.Unmarshal([]byte(s.YAML()), &result)
	return result
}
func (s *State) YAML() string {
	result, _ := yaml.Marshal(s)
	return string(result)
}

// Simple stringer for State.
func (s *State) String() string {
	return s.YAML()
}
func (s *State) ContainsVirtualInterfaces() bool {
	return len(s.Network.Bonds) > 0 || len(s.Network.Bridges) > 0
}

func (d *Device) Clear() {
	d.Raw = nil
}

// This overrides the State type [1] so we can do a custom marshaling of
// netplan yaml without the need to have golang code representing the
// netplan schema.

// [1] https://github.com/kubernetes/kube-openapi/tree/master/pkg/generators
func (Device) OpenAPISchemaType() []string { return []string{"object"} }

// We are using behind the scenes the golang encode/json so we need to return
// json here for golang to work well, the upper yaml parser will convert it
// to yaml making nmstate yaml transparent to kubernetes-nmstate.
func (d Device) MarshalJSON() (output []byte, err error) {
	if output, err = yaml.YAMLToJSON([]byte(d.Raw)); err != nil {
		err = fmt.Errorf("failed to convert YAML to JSON: %w", err)
	}
	return //nolint:revive
}

// Bypass State parsing and directly store it as yaml string to later on
// pass it to namestatectl using it as transparet data at kubernetes-nmstate.
func (d *Device) UnmarshalJSON(b []byte) error {
	output, err := yaml.JSONToYAML(b)
	if err != nil {
		return fmt.Errorf("faield to convert JSON to YAML: %w", err)
	}
	var outputMap map[string]interface{}
	if err := yaml.Unmarshal(output, &outputMap); err != nil {
		return fmt.Errorf("failed to unmarshal YAML: %w", err)
	}
	// Hack: fix for https://github.com/canonical/netplan/pull/329 (not in all versions)
	// Deduplicate call is needed because of netplan duplicating items in string arrays.
	deduplicateMap(outputMap)
	if output, err = yaml.Marshal(outputMap); err != nil {
		return fmt.Errorf("failed to marshal YAML: %w", err)
	}

	*d = Device{Raw: output}

	return nil
}

// Simple stringer for State.
func (d Device) String() string {
	return string(d.Raw)
}

// EqualsIgnoringSorting compares 2 devices, not only by Raw string but also after unmarshal, ignoring string slice order. This is a hack to not detect differences in virtual devices where the interfaces may be in different order (netplan not always outputs the same order).
func (d Device) EqualsIgnoringSorting(target Device) (bool, error) {
	if d.String() == target.String() {
		return true, nil
	}
	// Hack: fix for unpredictable order in netplan arrays.
	var dMap, tMap interface{}
	if err := yaml.Unmarshal(d.Raw, &dMap); err != nil {
		return false, fmt.Errorf("failed to unmarshal destination YAML: %w", err)
	}
	if err := yaml.Unmarshal(target.Raw, &tMap); err != nil {
		return false, fmt.Errorf("failed to unmarshal target YAML: %w", err)
	}
	return cmp.Equal(dMap, tMap, cmpopts.SortSlices(less)), nil
}
func less(a, b interface{}) bool {
	if aT, ok := a.(string); ok {
		if bT, ok := b.(string); ok {
			return aT < bT
		}
	}
	return false
}

// deduplicateMap recursively removes duplicate items from the slices in elems.
func deduplicateMap(elems map[string]interface{}) {
	for k, v := range elems {
		rVal := reflect.ValueOf(v)
		rType := reflect.TypeOf(v)
		if rType.Kind() == reflect.Map {
			iter := rVal.MapRange()
			subMap := make(map[string]interface{})
			for iter.Next() {
				subMap[iter.Key().String()] = iter.Value().Interface()
			}
			deduplicateMap(subMap)
			elems[k] = subMap
		} else if rType.Kind() == reflect.Slice {
			if subSliceAbstract, ok := v.([]interface{}); ok {
				elems[k] = deduplicateSlice(subSliceAbstract)
			}
		}
	}
}

// deduplicateSlice returns elems without duplicates, keeping the first occurrence.
func deduplicateSlice(elems []interface{}) []interface{} {
	resultMap := make(map[string]struct{})
	result := make([]interface{}, 0)
	for _, item := range elems {
		key := string(structhash.Sha1(item, 1))
		if _, exists := resultMap[key]; !exists {
			resultMap[key] = struct{}{}
			result = append(result, item)
		}
	}
	return result
}
