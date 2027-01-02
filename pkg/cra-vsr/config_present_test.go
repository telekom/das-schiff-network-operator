/*
Copyright 2027.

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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
)

const bootingConfig = `<config xmlns="urn:6wind:vrouter"/>`

// startRestartTestServer starts a router whose configuration has one more VLAN
// after an apply than after a restart.
func startRestartTestServer(t *testing.T) (*ncTestServer, *Manager) {
	t.Helper()
	workNS := *LookupNS(manager.startup, manager.WorkNSName)
	interfaces := *workNS.Interfaces
	interfaces.VLANs = append(append([]VLAN{}, interfaces.VLANs...), VLAN{Name: "vlan.500"})
	workNS.Interfaces = &interfaces
	srv := startNCTestServer(t, &ncTestServer{applied: ncTestConfig(t, &VRouter{Namespaces: []Namespace{workNS}})})
	return srv, newNCTestManager(t, srv.addr)
}

func requirePresent(t *testing.T, m *Manager, want bool) {
	t.Helper()
	present, err := m.ConfigPresent(context.Background())
	require.NoError(t, err)
	require.Equal(t, want, present)
}

func TestConfigPresent_RouterRestart(t *testing.T) {
	ctx := context.Background()
	spec := &v1alpha1.NodeNetworkConfigSpec{}
	srv, m := startRestartTestServer(t)

	restart := func(running string) {
		select { // a reconnect of the agent signals as well
		case <-m.SessionLost():
		default:
		}
		srv.restart(running)
		select {
		case <-m.SessionLost():
		case <-time.After(5 * time.Second):
			require.Fail(t, "the restart is not noticed without a request")
		}
	}

	requirePresent(t, m, false) // nothing applied by this agent process yet
	require.NoError(t, m.ApplyConfiguration(ctx, spec, true))
	requirePresent(t, m, true)

	restart(bootingConfig)
	_, err := m.ConfigPresent(ctx)
	require.ErrorContains(t, err, "router is not ready")

	restart(srv.startup)
	requirePresent(t, m, false)
	require.NoError(t, m.ApplyConfiguration(ctx, spec, true))
	requirePresent(t, m, true)

	restart(srv.applied) // only the session is lost
	requirePresent(t, m, true)
}

func TestApplyConfiguration_BootingRouter(t *testing.T) {
	srv, m := startRestartTestServer(t)
	srv.restart(bootingConfig)

	err := m.ApplyConfiguration(context.Background(), &v1alpha1.NodeNetworkConfigSpec{}, true)
	require.ErrorContains(t, err, "router is not ready")
	_, commits := srv.stats()
	require.Empty(t, commits)
}

func TestApplyConfiguration_UsesTheCurrentStartupConfig(t *testing.T) {
	srv, m := startRestartTestServer(t)
	m.startupXML = []byte("<old/>")

	require.NoError(t, m.ApplyConfiguration(context.Background(), &v1alpha1.NodeNetworkConfigSpec{}, true))
	require.Equal(t, srv.startup, string(m.startupXML))
}

// A restart right after the commit must not turn what is left into the baseline.
func TestApplyConfiguration_RestartBeforeReadBack(t *testing.T) {
	srv, m := startRestartTestServer(t)
	reads := 0
	srv.drop = func(_ int, op string) bool { // called with mu held
		if op != string(Running) {
			return false
		}
		reads++
		if reads != 2 {
			return false
		}
		srv.running = srv.startup
		return true
	}

	require.NoError(t, m.ApplyConfiguration(context.Background(), &v1alpha1.NodeNetworkConfigSpec{}, true))
	requirePresent(t, m, false)
}

// Without an answer to the commit, the router may run the old or the new
// configuration. The names of the apply before say nothing about it.
func TestApplyConfiguration_UnknownCommitOutcome(t *testing.T) {
	for name, lost := range map[string]bool{"timeout": false, "session lost": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			spec := &v1alpha1.NodeNetworkConfigSpec{}
			srv, m := startRestartTestServer(t)
			require.NoError(t, m.ApplyConfiguration(ctx, spec, true))
			requirePresent(t, m, true)

			m.nc.timeout = time.Second
			srv.mu.Lock()
			srv.drop = func(_ int, op string) bool {
				srv.hang.Store(op == opCommit)
				return lost && op == opCommit
			}
			srv.mu.Unlock()
			require.Error(t, m.ApplyConfiguration(ctx, spec, true))
			requirePresent(t, m, false)
		})
	}
}

// A reply that stops in the middle must not hold the session lock for ever.
func TestSend_EndsAStalledReply(t *testing.T) {
	for name, request := range map[string]func(context.Context, *Manager) error{
		"read":   func(ctx context.Context, m *Manager) error { _, err := m.ConfigPresent(ctx); return err },
		opCommit: func(ctx context.Context, m *Manager) error { _, err := m.nc.commitOnce(ctx); return err },
	} {
		t.Run(name, func(t *testing.T) {
			srv, m := startRestartTestServer(t)
			m.nc.timeout = time.Second
			requirePresent(t, m, false)

			srv.stall.Store(true)
			done := make(chan error, 1)
			go func() { done <- request(context.Background(), m) }()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(5 * time.Second):
				require.FailNow(t, "the request is still blocked")
			}
			srv.stall.Store(false)

			requirePresent(t, m, false)
			sessions, _ := srv.stats()
			require.Equal(t, 2, sessions, "the next request uses a new session")
			require.Len(t, m.SessionLost(), 1)
		})
	}
}

func TestNewNetconf_ConnectTimeout(t *testing.T) {
	require.Equal(t, connectTimeout, NewNetconf(nil, "", "", time.Minute).sshConfig.Timeout)
}

func TestSend_DropsASilentSession(t *testing.T) {
	for name, request := range map[string]func(context.Context, *Manager) error{
		"CRA_TIMEOUT": func(ctx context.Context, m *Manager) error {
			_, err := m.ConfigPresent(ctx)
			return err
		},
		"deadline of a metrics scrape": func(ctx context.Context, m *Manager) error {
			m.nc.timeout = time.Minute
			ctx, cancel := context.WithTimeout(ctx, minSilence+time.Second)
			defer cancel()
			_, err := m.GetMetrics(ctx)
			return err
		},
		opCommit: func(ctx context.Context, m *Manager) error {
			lost, err := m.nc.commitOnce(ctx)
			require.False(t, lost)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, m := startRestartTestServer(t)
			m.nc.timeout = time.Second
			requirePresent(t, m, false)

			srv.hang.Store(true)
			require.ErrorIs(t, request(context.Background(), m), context.DeadlineExceeded)
			srv.hang.Store(false)

			requirePresent(t, m, false)
			sessions, _ := srv.stats()
			require.Equal(t, 2, sessions, "the next request uses a new session")
			require.Len(t, m.SessionLost(), 1)
		})
	}
}

// The last request of a metrics scrape may run out of time on a healthy session.
func TestSend_KeepsTheSessionAfterAShortWait(t *testing.T) {
	srv, m := startRestartTestServer(t)
	requirePresent(t, m, false)

	srv.hang.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := m.GetMetrics(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	srv.hang.Store(false)

	requirePresent(t, m, false)
	sessions, _ := srv.stats()
	require.Equal(t, 1, sessions)
	require.Empty(t, m.SessionLost())
}

func TestFindWorkNSName_VRFWithoutInterfaces(t *testing.T) {
	_, err := manager.findWorkNSName(&VRouter{Namespaces: []Namespace{{Name: "hbn", VRFs: []VRF{{Name: "cluster"}}}}})
	require.Error(t, err)
}

func TestGetKPIMetrics_NoLongerInStartup(t *testing.T) {
	m := newNCTestManager(t, "")
	m.startup = &VRouter{}
	_, err := m.GetKPIMetrics(context.Background())
	require.ErrorContains(t, err, "no longer enabled")
}

func TestManager_WaitsForTheSessionLock(t *testing.T) {
	_, m := startRestartTestServer(t)
	require.NoError(t, m.lock(context.Background())) // a long-running apply
	defer m.unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := m.ConfigPresent(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = m.GetKPIMetrics(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
