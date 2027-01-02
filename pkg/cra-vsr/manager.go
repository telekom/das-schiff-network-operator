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
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-logr/logr"

	"github.com/telekom/das-schiff-network-operator/api/v1alpha1"
	"github.com/telekom/das-schiff-network-operator/pkg/config"
	"github.com/telekom/das-schiff-network-operator/pkg/helpers/types"
)

const (
	vrfTableStart = 50
	vrfTableEnd   = 80

	bridgePrefix   = "br."
	vxlanPrefix    = "vx."
	layer2SVI      = "l2."
	vlanPrefix     = "vlan."
	loopbackPrefix = "lo."

	underlayInterfaceName = "dum.underlay"

	vxlanPort  = 4789
	defaultMtu = 9000

	baseConfigPath = "/etc/cra/config/base-config.yaml"
)

type FeatureFlags struct {
	SupportsSegmentationOffload bool
}

type GetSchemaInput struct {
	XMLName    xml.Name `xml:"urn:ietf:params:xml:ns:yang:ietf-netconf-monitoring get-schema"`
	Identifier string   `xml:"identifier"`
}

type GetSchemaOutput struct {
	Data string `xml:"data"`
}

type Manager struct {
	// session serializes the use of nc (and of running, which changes with
	// it) between the reconciler and the metrics collector: an apply holds it
	// for the whole edit, edit, commit sequence. It is a one-slot channel
	// rather than a sync.Mutex so that a waiter gives up when its context
	// expires instead of blocking a scrape behind a slow apply.
	session chan struct{}

	logger       logr.Logger
	baseConfig   *config.BaseConfig
	timeout      time.Duration
	startupXML   []byte
	WorkNSName   string
	KpiNSName    string
	startup      *VRouter
	running      *VRouter
	applied      map[string]bool // configNames of the router after the last apply
	nc           *Netconf
	featureFlags FeatureFlags
}

// LocalASN returns the local (platform-side) BGP autonomous system number from
// the manager's base config.
func (m *Manager) LocalASN() int {
	return m.baseConfig.LocalASN
}

func (m *Manager) SupportsSegmentationOffload() bool {
	return m.featureFlags.SupportsSegmentationOffload
}

type Metrics struct {
	State            VRouter
	V4RouteSummaries map[string]ShowRouteSummaryOutput
	V6RouteSummaries map[string]ShowRouteSummaryOutput
	Neighbors        ShowNeighborsOutput
	BridgeFDB        ShowBridgeFDBOutput
}

func NewManager(
	urls []string,
	user, password string,
	timeout time.Duration,
	logger logr.Logger,
) (*Manager, error) {
	m := &Manager{
		session: make(chan struct{}, 1),
		logger:  logger,
		timeout: timeout,
		nc:      NewNetconf(urls, user, password, timeout),
	}
	ctx := context.Background()

	baseConfig, err := config.LoadBaseConfig(baseConfigPath)
	if err != nil {
		return nil, fmt.Errorf("error loading base config: %w", err)
	}

	if net.ParseIP(baseConfig.VTEPLoopbackIP).To4() == nil {
		return nil, fmt.Errorf(
			"VTEPLoopbackIP is not IPv4 in base config: %s",
			baseConfig.VTEPLoopbackIP,
		)
	}
	m.baseConfig = baseConfig

	err = m.nc.Open(ctx)
	if err != nil {
		return nil, err
	}

	if err := m.loadStartup(ctx); err != nil {
		return nil, err
	}

	m.running = &VRouter{}
	err = m.nc.GetUnmarshal(ctx, Running, "/config", m.running)
	if err != nil {
		return nil, err
	}

	// The names stay as they are until the agent restarts, so that the metrics
	// can read them without the lock.
	m.WorkNSName, err = m.findWorkNSName(m.startup)
	if err != nil {
		return nil, err
	}

	m.KpiNSName = m.findKpiNSName(m.startup)

	m.detectSegmentationOffloadSupport(ctx)

	return m, nil
}

// lock acquires the NETCONF session, or fails once ctx is done.
func (m *Manager) lock(ctx context.Context) error {
	select {
	case m.session <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for the NETCONF session: %w", ctx.Err())
	}
}

func (m *Manager) unlock() {
	<-m.session
}

// loadStartup reads the startup configuration, the base of every apply. Except
// in NewManager, the caller holds the lock.
func (m *Manager) loadStartup(ctx context.Context) error {
	startup := &VRouter{}
	data, err := m.nc.Get(ctx, Startup, "/config")
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(data, startup); err != nil {
		return fmt.Errorf("failed to un-marshal startup config (%d bytes): %w", len(data), err)
	}
	if _, err := m.findWorkNSName(startup); err != nil {
		return fmt.Errorf("startup configuration is not complete: %w", err)
	}

	m.startupXML = data
	m.startup = startup
	return nil
}

// loadRunning reads the running configuration. It fails while a booting router
// has not loaded its base configuration yet. The caller holds the lock.
func (m *Manager) loadRunning(ctx context.Context) (*VRouter, error) {
	running := &VRouter{}
	if err := m.nc.GetUnmarshal(ctx, Running, "/config", running); err != nil {
		return nil, err
	}
	if _, err := m.findWorkNSName(running); err != nil {
		return nil, fmt.Errorf("router is not ready: %w", err)
	}
	return running, nil
}

func (m *Manager) detectSegmentationOffloadSupport(ctx context.Context) {
	if err := m.lock(ctx); err != nil {
		m.featureFlags.SupportsSegmentationOffload = false
		return
	}
	defer m.unlock()

	req := GetSchemaInput{
		Identifier: "vrouter-vlan",
	}
	out := GetSchemaOutput{}

	if err := m.nc.RPC(ctx, &req, &out); err == nil && strings.Contains(out.Data, "tso-enabled") {
		m.featureFlags.SupportsSegmentationOffload = true
		return
	}

	m.featureFlags.SupportsSegmentationOffload = false
}

func (m *Manager) findWorkNSName(vrouter *VRouter) (string, error) {
	for _, ns := range vrouter.Namespaces {
		if ns.Interfaces != nil {
			for _, infra := range ns.Interfaces.Infras {
				if infra.Name == m.baseConfig.TrunkInterfaceName {
					return ns.Name, nil
				}
			}
		}
		for _, vrf := range ns.VRFs {
			if vrf.Interfaces == nil {
				continue // not loaded yet
			}
			for _, infra := range vrf.Interfaces.Infras {
				if infra.Name == m.baseConfig.TrunkInterfaceName {
					return ns.Name, nil
				}
			}
		}
	}

	return "", fmt.Errorf("failed to found working NetNS")
}

func (*Manager) findKpiNSName(vrouter *VRouter) string {
	for _, ns := range vrouter.Namespaces {
		if ns.KPI == nil {
			continue
		}
		if ns.KPI.Telegraf == nil || !ns.KPI.Telegraf.Enabled {
			continue
		}
		if ns.KPI.Telegraf.Metrics == nil || !ns.KPI.Telegraf.Metrics.Enabled {
			continue
		}
		return ns.Name
	}

	return ""
}

func (m *Manager) isReservedVRF(name string) bool {
	return name == m.baseConfig.ManagementVRF.Name || name == m.baseConfig.ClusterVRF.Name
}

// maxApplyAttempts bounds how often ApplyConfiguration restarts its edit
// sequence after the NETCONF session was re-opened in the middle of it.
const maxApplyAttempts = 3

func (m *Manager) ApplyConfiguration(
	ctx context.Context,
	nodeCfg *v1alpha1.NodeNetworkConfigSpec,
	keepSendRedirects bool,
) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.unlock()

	for range maxApplyAttempts {
		reopened, err := m.apply(ctx, nodeCfg, keepSendRedirects)
		if err != nil {
			return err
		}
		if !reopened {
			return nil
		}
		m.logger.Info("NETCONF session was re-opened during apply, restarting the edit sequence")
	}

	return fmt.Errorf("NETCONF session was re-opened during each of %d apply attempts", maxApplyAttempts)
}

// apply resets the candidate to the startup config, merges the node config and
// commits. Send re-opens a dropped session and retries the request there, but
// the edits of the old session may not be in the candidate of the new one, and
// the router may have restarted with another startup config. apply therefore
// commits only on the session that saw a ready router, read the startup config
// and made both edits. It reports reopened=true, without committing, when the
// session changed on the way or closed during the commit. The sequence is
// idempotent, so the caller simply runs it again.
func (m *Manager) apply(ctx context.Context, nodeCfg *v1alpha1.NodeNetworkConfigSpec, keepSendRedirects bool) (reopened bool, err error) {
	if _, err := m.loadRunning(ctx); err != nil {
		return false, err
	}
	opens := m.nc.opens

	if err := m.loadStartup(ctx); err != nil {
		return false, err
	}
	vrouter, err := m.makeVRouter(nodeCfg, keepSendRedirects)
	if err != nil {
		return false, err
	}

	if err := m.nc.Edit(ctx, Candidate, Replace, m.startupXML); err != nil {
		return false, err
	}
	if err := m.nc.Edit(ctx, Candidate, Merge, &VRouterConfig{VRouter: *vrouter}); err != nil {
		return false, err
	}
	if m.nc.opens != opens {
		return true, nil
	}

	if lost, err := m.nc.commitOnce(ctx); lost || err != nil {
		if lost || errors.Is(err, context.DeadlineExceeded) {
			m.applied = nil // the router may have committed or not
		}
		return lost, err
	}
	m.running = vrouter

	// Only the session that committed shows what the apply left behind. Without
	// this list, ConfigPresent asks for another apply.
	m.applied = nil
	running, err := m.loadRunning(ctx)
	if err != nil || m.nc.opens != opens {
		m.logger.Info("could not read back the applied configuration", "error", err)
		return false, nil
	}
	m.applied = configNames(running)
	return false, nil
}

// SessionLost signals that an open NETCONF session was closed, for example by a
// restart of the router.
func (m *Manager) SessionLost() <-chan struct{} {
	return m.nc.lost
}

// ConfigPresent reports whether the router still has every named object
// (interface, VRF, route map, ...) it had after the last ApplyConfiguration. A
// restarted router has only its startup configuration. It fails while the
// router is away or not ready for an apply.
func (m *Manager) ConfigPresent(ctx context.Context) (bool, error) {
	if err := m.lock(ctx); err != nil {
		return false, err
	}
	defer m.unlock()

	running, err := m.loadRunning(ctx)
	if err != nil {
		return false, err
	}
	if m.applied == nil {
		return false, nil
	}
	names := configNames(running)
	for name := range m.applied {
		if !names[name] {
			m.logger.Info("router lost its configuration", "missing", name)
			return false, nil
		}
	}
	return true, nil
}

// configNames lists the path of every list entry with a name in a configuration.
func configNames(vrouter *VRouter) map[string]bool {
	names := map[string]bool{}
	var walk func(path string, v reflect.Value)
	walk = func(path string, v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if !v.IsNil() {
				walk(path, v.Elem())
			}
		case reflect.Slice:
			for i := range v.Len() {
				walk(path, v.Index(i))
			}
		case reflect.Struct:
			if name := v.FieldByName("Name"); name.IsValid() && name.Kind() == reflect.String {
				path += "[" + name.String() + "]"
				names[path] = true
			}
			for i := range v.NumField() {
				walk(path+"/"+v.Type().Field(i).Name, v.Field(i))
			}
		}
	}
	walk("", reflect.ValueOf(vrouter))
	return names
}

func (m *Manager) makeVRouter(nodeCfg *v1alpha1.NodeNetworkConfigSpec, keepSendRedirects bool) (*VRouter, error) {
	vrouter := &VRouter{
		Routing: &GlobalRouting{
			NCOperation: Replace,
			BGP:         &GlobalBGP{},
		},
	}

	ns := Namespace{
		Name:       m.WorkNSName,
		Interfaces: &Interfaces{},
		Routing: &Routing{
			NCOperation: Replace,
			BGP:         &BGP{},
		},
	}

	l3 := NewLayer3(nodeCfg, &ns, m)
	if err := l3.setup(); err != nil {
		return nil, err
	}

	l2 := NewLayer2(nodeCfg, &ns, m)
	if err := l2.setup(); err != nil {
		return nil, err
	}

	bgp := NewLayerBGP(nodeCfg, vrouter, &ns, m)
	if err := bgp.setup(); err != nil {
		return nil, err
	}

	if !keepSendRedirects {
		disableSendRedirects(&ns)
	}

	m.setupKPI(vrouter, &ns)

	vrouter.Namespaces = append(vrouter.Namespaces, ns)

	return vrouter, nil
}

func (m *Manager) setupKPI(vrouter *VRouter, newNS *Namespace) {
	if m.KpiNSName == "" {
		return
	}

	kpiNS := LookupNS(vrouter, m.KpiNSName)
	if kpiNS == nil {
		vrouter.Namespaces = append(vrouter.Namespaces, Namespace{
			Name: m.KpiNSName,
		})
		kpiNS = LookupNS(vrouter, m.KpiNSName)
	}

	if kpiNS.KPI == nil {
		kpiNS.KPI = &KPI{
			Telegraf: &Telegraf{
				Enabled: true,
				Metrics: &TelegrafMetrics{
					Enabled: true,
				},
			},
		}
	}

	setupMonitoredIntfs := func(nsName string, intfs *Interfaces) {
		if intfs == nil {
			return
		}

		metrics := kpiNS.KPI.Telegraf.Metrics
		for i := range intfs.Physicals {
			phys := &intfs.Physicals[i]
			metrics.MonitoredIntfs = append(metrics.MonitoredIntfs, MonitoredIntf{
				Name:      phys.Name,
				Namespace: nsName,
			})
		}
		for i := range intfs.Bridges {
			br := &intfs.Bridges[i]
			metrics.MonitoredIntfs = append(metrics.MonitoredIntfs, MonitoredIntf{
				Name:      br.Name,
				Namespace: nsName,
			})
		}
		for i := range intfs.VXLANs {
			vx := &intfs.VXLANs[i]
			metrics.MonitoredIntfs = append(metrics.MonitoredIntfs, MonitoredIntf{
				Name:      vx.Name,
				Namespace: nsName,
			})
		}
		for i := range intfs.VLANs {
			vl := &intfs.VLANs[i]
			metrics.MonitoredIntfs = append(metrics.MonitoredIntfs, MonitoredIntf{
				Name:      vl.Name,
				Namespace: nsName,
			})
		}
	}

	for _, ns := range []*Namespace{
		LookupNS(m.startup, "main"),
		LookupNS(m.startup, m.WorkNSName),
		newNS,
	} {
		if ns == nil {
			continue
		}
		setupMonitoredIntfs(ns.Name, ns.Interfaces)
		for _, vrf := range ns.VRFs {
			setupMonitoredIntfs(ns.Name, vrf.Interfaces)
		}
	}
}

func (*Manager) xpath(prefix string, paths []string) string {
	for i := range paths {
		paths[i] = prefix + paths[i]
	}
	return strings.Join(paths, " | ")
}

func (m *Manager) GetMetrics(ctx context.Context) (*Metrics, error) {
	if err := m.lock(ctx); err != nil {
		return nil, fmt.Errorf("get metrics: %w", err)
	}
	defer m.unlock()

	metrics := Metrics{
		State:            VRouter{},
		V4RouteSummaries: map[string]ShowRouteSummaryOutput{},
		V6RouteSummaries: map[string]ShowRouteSummaryOutput{},
		Neighbors:        ShowNeighborsOutput{},
		BridgeFDB:        ShowBridgeFDBOutput{},
	}

	xpath := m.xpath("/state/vrf[name='"+m.WorkNSName+"']", []string{
		"/routing/evpn",
		"/routing/bgp/as",
		"/routing/bgp/neighbor",
		"/routing/bgp/neighbor-group",
		"/routing/bgp/unnumbered-neighbor",
		"/l3vrf/table-id",
		"/l3vrf/routing/evpn",
		"/l3vrf/routing/bgp/as",
		"/l3vrf/routing/bgp/neighbor",
		"/l3vrf/routing/bgp/neighbor-group",
		"/l3vrf/routing/bgp/unnumbered-neighbor",
	})
	err := m.nc.GetUnmarshal(ctx, Operational, xpath, &metrics.State)
	if err != nil {
		return nil, fmt.Errorf("get-state failed in metrics: %w", err)
	}

	workns := LookupNS(&metrics.State, m.WorkNSName)
	if workns == nil {
		return nil, fmt.Errorf("work-ns not found in metrics state")
	}

	vrfList := []string{"default"}
	for i := range workns.VRFs {
		vrfList = append(vrfList, workns.VRFs[i].Name)
	}

	for _, name := range vrfList {
		req4 := ShowIPv4RouteSummaryInput{
			Namespace: &m.WorkNSName,
			VRF:       types.ToPtr(name),
		}
		out := ShowRouteSummaryOutput{}
		if err := m.nc.RPC(ctx, &req4, &out); err != nil {
			return nil, fmt.Errorf("show-ipv4-route-summary failed in metrics: %w", err)
		}
		metrics.V4RouteSummaries[name] = out

		req6 := ShowIPv6RouteSummaryInput{
			Namespace: &m.WorkNSName,
			VRF:       types.ToPtr(name),
		}
		out = ShowRouteSummaryOutput{}
		if err := m.nc.RPC(ctx, &req6, &out); err != nil {
			return nil, fmt.Errorf("show-ipv6-route-summary failed in metrics: %w", err)
		}
		metrics.V6RouteSummaries[name] = out
	}

	{
		req := ShowNeighborsInput{
			Namespace: &m.WorkNSName,
		}
		if err := m.nc.RPC(ctx, &req, &metrics.Neighbors); err != nil {
			return nil, fmt.Errorf("show-neighbors failed in metrics: %w", err)
		}
	}

	{
		req := ShowBridgeFDBInput{
			Namespace: &m.WorkNSName,
		}
		if err := m.nc.RPC(ctx, &req, &metrics.BridgeFDB); err != nil {
			return nil, fmt.Errorf("show-bridge-fdb failed in metrics: %w", err)
		}
	}

	return &metrics, nil
}

func (m *Manager) SendHttpRequest(ctx context.Context, url string) ([]byte, error) {
	httpClient := http.Client{
		Timeout: m.timeout,
	}

	req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}

	res, err := httpClient.Do(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("error when sending request: %w", err)
	}

	resBody, err := func() ([]byte, error) {
		defer res.Body.Close()
		return io.ReadAll(res.Body)
	}()
	if err != nil {
		return nil, fmt.Errorf("error reading response body: %w", err)
	}

	return resBody, nil
}

func (m *Manager) GetKPIMetrics(ctx context.Context) ([]byte, error) {
	if m.KpiNSName == "" {
		return nil, fmt.Errorf("KPI metrics have not been enabled in vsr")
	}

	if err := m.lock(ctx); err != nil {
		return nil, fmt.Errorf("get KPI metrics: %w", err)
	}
	ns := LookupNS(m.startup, m.KpiNSName)
	m.unlock()
	if ns == nil || ns.KPI == nil || ns.KPI.Telegraf == nil {
		return nil, fmt.Errorf("KPI metrics are no longer enabled in vsr")
	}
	if len(ns.KPI.Telegraf.Clients) == 0 {
		return nil, fmt.Errorf("KPI metrics are not exported by vsr")
	}

	for _, kpiClient := range ns.KPI.Telegraf.Clients {
		//nolint:revive
		url := fmt.Sprintf("http://%s:%d/metrics", kpiClient.Address, kpiClient.Port)

		resBody, err := m.SendHttpRequest(ctx, url)
		if err != nil {
			fmt.Println(err)
			continue
		}

		return resBody, nil
	}

	return nil, fmt.Errorf("all KPIs clients have failed to reply")
}
