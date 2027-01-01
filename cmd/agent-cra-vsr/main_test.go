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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap/zapcore"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
)

func TestCraHostKeyCallback(t *testing.T) {
	const (
		knownHostsEnv = "CRA_SSH_KNOWN_HOSTS"
		insecureEnv   = "CRA_SSH_INSECURE_IGNORE_HOST_KEY"
	)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		env      map[string]string
		wantErr  bool
		wantWarn bool
	}{
		{name: "neither set", wantWarn: true},
		{name: "insecure", env: map[string]string{insecureEnv: "true"}, wantWarn: true},
		{name: "known_hosts", env: map[string]string{knownHostsEnv: knownHosts}},
		{name: "known_hosts and insecure=false", env: map[string]string{knownHostsEnv: knownHosts, insecureEnv: "false"}},
		{name: "known_hosts and insecure=true", env: map[string]string{knownHostsEnv: knownHosts, insecureEnv: "true"}, wantErr: true},
		{name: "insecure=false only", env: map[string]string{insecureEnv: "false"}, wantErr: true},
		{name: "empty known_hosts", env: map[string]string{knownHostsEnv: ""}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range []string{knownHostsEnv, insecureEnv} {
				t.Setenv(key, "") // restores the original value after the test
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			// The warning must be visible at the least verbose documented level.
			var logs bytes.Buffer
			oldLog := setupLog
			setupLog = zap.New(zap.WriteTo(&logs), zap.Level(zapcore.ErrorLevel))
			t.Cleanup(func() { setupLog = oldLog })

			callback, err := craHostKeyCallback()
			if (err != nil) != tc.wantErr {
				t.Fatalf("craHostKeyCallback() error = %v, want error: %t", err, tc.wantErr)
			}
			if (callback != nil) == tc.wantErr {
				t.Fatalf("craHostKeyCallback() callback set = %t, want %t", callback != nil, !tc.wantErr)
			}
			if got := strings.Contains(logs.String(), "host keys are not verified"); got != tc.wantWarn {
				t.Fatalf("warning logged = %t, want %t: %s", got, tc.wantWarn, logs.String())
			}
		})
	}
}
