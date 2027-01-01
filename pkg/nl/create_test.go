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

package nl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeIntfName(t *testing.T) {
	valid := []string{"eth0", "br.l2.100", "vr.cluster", "vlan-100_x@y", "vlan\u2003x", "alll", strings.Repeat("a", 15)}
	for _, name := range valid {
		got, err := sanitizeIntfName(name)
		if err != nil {
			t.Errorf("sanitizeIntfName(%q) returned error: %v", name, err)
		}
		if got != name {
			t.Errorf("sanitizeIntfName(%q) = %q, want unchanged name", name, got)
		}
	}

	invalid := []string{
		"", ".", "..",
		"../eth0", "a/b", "/etc", `a\b`,
		"eth0:1", "eth 0", "eth0\n", "eth\t0", "eth\v0", "eth\u00a00", "eth\x000",
		"all", "default",
		strings.Repeat("a", 16),
	}
	for _, name := range invalid {
		if got, err := sanitizeIntfName(name); err == nil {
			t.Errorf("sanitizeIntfName(%q) = %q, want error", name, got)
		}
	}
}

func setupProcSysNet(t *testing.T, intfs ...string) string {
	t.Helper()
	dir := t.TempDir()
	old := procSysNetPath
	procSysNetPath = dir
	t.Cleanup(func() { procSysNetPath = old })

	for _, intf := range intfs {
		confDir := filepath.Join(dir, "ipv6", "conf", intf)
		if err := os.MkdirAll(confDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(confDir, "addr_gen_mode"), []byte("0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSetEUIAutogeneration(t *testing.T) {
	dir := setupProcSysNet(t, "eth0")
	file := filepath.Join(dir, "ipv6", "conf", "eth0", "addr_gen_mode")

	for _, tc := range []struct {
		generateEUI bool
		want        string
	}{
		{generateEUI: false, want: "1\n"},
		{generateEUI: true, want: "0\n"},
	} {
		if err := SetEUIAutogeneration("eth0", tc.generateEUI); err != nil {
			t.Fatalf("SetEUIAutogeneration(eth0, %t) returned error: %v", tc.generateEUI, err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Fatalf("SetEUIAutogeneration(eth0, %t) wrote %q, want %q", tc.generateEUI, got, tc.want)
		}
	}
}

func TestSetEUIAutogenerationErrors(t *testing.T) {
	dir := setupProcSysNet(t, "eth0")

	// A name that would escape the interface directory must be rejected
	// before any file is opened, not rewritten to another interface.
	if err := SetEUIAutogeneration("../conf/eth0", false); err == nil {
		t.Fatal("expected error for path traversal in interface name")
	}
	got, err := os.ReadFile(filepath.Join(dir, "ipv6", "conf", "eth0", "addr_gen_mode"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "0\n" {
		t.Fatalf("addr_gen_mode of eth0 was modified: %q", got)
	}

	// A missing sysctl must not be created, even if the interface directory exists.
	if err := os.MkdirAll(filepath.Join(dir, "ipv6", "conf", "missing0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SetEUIAutogeneration("missing0", false); err == nil {
		t.Fatal("expected error for interface without addr_gen_mode")
	}
	if _, err := os.Stat(filepath.Join(dir, "ipv6", "conf", "missing0", "addr_gen_mode")); !os.IsNotExist(err) {
		t.Fatalf("addr_gen_mode was created for missing interface: %v", err)
	}
}
