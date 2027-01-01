/*
Copyright 2025.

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

package cra

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func newHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestHostKeyCallbackKnownHosts(t *testing.T) {
	const hostname = "169.254.33.1:830"
	remote := &net.TCPAddr{IP: net.ParseIP("169.254.33.1"), Port: 830}
	trusted := newHostKey(t)

	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, trusted) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	callback, err := HostKeyCallback(path, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := callback(hostname, remote, trusted); err != nil {
		t.Fatalf("trusted host key rejected: %v", err)
	}
	if err := callback(hostname, remote, newHostKey(t)); err == nil {
		t.Fatal("unknown host key accepted")
	}
}

func TestHostKeyCallbackInsecure(t *testing.T) {
	callback, err := HostKeyCallback("", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := callback("169.254.33.1:830", &net.TCPAddr{}, newHostKey(t)); err != nil {
		t.Fatalf("insecure callback rejected a key: %v", err)
	}
}

func TestHostKeyCallbackErrors(t *testing.T) {
	existing := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		knownHosts string
		insecure   bool
	}{
		"neither configured":  {},
		"both configured":     {knownHosts: existing, insecure: true},
		"missing known_hosts": {knownHosts: filepath.Join(t.TempDir(), "missing")},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := HostKeyCallback(tc.knownHosts, tc.insecure); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
