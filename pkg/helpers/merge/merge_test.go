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

package merge

import (
	"reflect"
	"testing"

	yaml "gopkg.in/yaml.v2"
)

func TestYAML(t *testing.T) {
	tests := []struct {
		name    string
		sources []string
		strict  bool
		want    string
		wantErr bool
	}{
		{
			name:    "no content",
			sources: []string{"", "# comment only"},
			want:    "",
		},
		{
			name:    "maps are deep-merged",
			sources: []string{"a: {x: 1, y: 2}\nb: 1", "a: {y: 3, z: 4}"},
			want:    "a: {x: 1, y: 3, z: 4}\nb: 1",
		},
		{
			name:    "sequences are concatenated and deduplicated",
			sources: []string{"s: [1, 2, 3]", "s: [3, 4]"},
			want:    "s: [1, 2, 3, 4]",
		},
		{
			name:    "empty sequences",
			sources: []string{"s: []", "s: []"},
			want:    "s: []",
		},
		{
			name:    "explicit null overrides",
			sources: []string{"a: 1", "a: null"},
			want:    "a: null",
		},
		{
			name:    "type mismatch takes higher priority value",
			sources: []string{"a: [1]", "a: {b: 1}"},
			want:    "a: {b: 1}",
		},
		{
			name:    "type mismatch in strict mode",
			sources: []string{"a: [1]", "a: {b: 1}"},
			strict:  true,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sources := make([][]byte, 0, len(tt.sources))
			for _, s := range tt.sources {
				sources = append(sources, []byte(s))
			}

			got, err := YAML(sources, tt.strict)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.want == "" {
				if got.Len() != 0 {
					t.Fatalf("expected empty output, got %q", got.String())
				}
				return
			}

			var gotValue, wantValue interface{}
			if err := yaml.Unmarshal(got.Bytes(), &gotValue); err != nil {
				t.Fatalf("failed to unmarshal result: %v", err)
			}
			if err := yaml.Unmarshal([]byte(tt.want), &wantValue); err != nil {
				t.Fatalf("failed to unmarshal expectation: %v", err)
			}
			if !reflect.DeepEqual(gotValue, wantValue) {
				t.Fatalf("got %#v, want %#v", gotValue, wantValue)
			}
		})
	}
}

func TestMergeSequence(t *testing.T) {
	into := sequence{"a", "b"}
	from := sequence{"b", "c"}

	got, err := mergeSequence(into, from)
	if err != nil {
		t.Fatal(err)
	}

	if want := (sequence{"a", "b", "c"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if want := (sequence{"a", "b"}); !reflect.DeepEqual(into, want) {
		t.Fatalf("into was modified: %v", into)
	}
	if got, err := mergeSequence(nil, nil); err != nil || len(got) != 0 {
		t.Fatalf("merging empty sequences returned %v, %v", got, err)
	}
}
