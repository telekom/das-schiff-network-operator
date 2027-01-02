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
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"nemith.io/netconf"
	"nemith.io/netconf/rpc"
	ncssh "nemith.io/netconf/transport/ssh"
)

type Datastore string

const (
	Running     Datastore = "running"
	Candidate   Datastore = "candidate"
	Startup     Datastore = "startup"
	Operational Datastore = "operational"
)

type Operation string

const (
	Merge   Operation = "merge"
	Replace Operation = "replace"
	None    Operation = "none"
)

type GetData struct {
	XMLName            xml.Name  `xml:"urn:ietf:params:xml:ns:yang:ietf-netconf-nmda get-data"`
	XmlnsDatastoreAttr string    `xml:"xmlns:ds,attr"`
	Datastore          Datastore `xml:"datastore"`
	Filter             string    `xml:"xpath-filter,omitempty"`
}

//nolint:revive
type GetDataReply struct {
	netconf.RPCReply
	Data struct {
		Payload []byte `xml:",innerxml"`
	} `xml:"data"`
}

type EditData struct {
	XMLName            xml.Name  `xml:"urn:ietf:params:xml:ns:yang:ietf-netconf-nmda edit-data"`
	XmlnsBaseAttr      string    `xml:"xmlns:nc,attr"`
	XmlnsDatastoreAttr string    `xml:"xmlns:ds,attr"`
	Datastore          Datastore `xml:"datastore"`
	Operation          Operation `xml:"default-operation,omitempty"`
	Data               any       `xml:"config,omitempty"`
}

type RPCReply struct {
	netconf.RPCReply
	Refresh []byte `xml:"refresh-rpc,omitempty"`
	Status  []byte `xml:"status-rpc,omitempty"`
	Stop    []byte `xml:"stop-command,omitempty"`
	Exit    *int   `xml:"exit-code,omitempty"`
	Body    []byte `xml:",innerxml"`
}

type Netconf struct {
	// opens counts the sessions opened so far. Callers compare it before and
	// after a sequence of RPCs to detect that Send re-opened the session.
	opens uint64

	session   *netconf.Session
	transport *watchedTransport // of session
	timeout   time.Duration
	sshConfig *ssh.ClientConfig
	urls      []string
	lost      chan struct{} // see Manager.SessionLost
}

// watchedTransport reports the end of an established session: the session closes
// its transport as soon as the connection breaks, also while no request runs.
type watchedTransport struct {
	*ncssh.Transport
	established atomic.Bool
	lost        chan<- struct{}
}

func (t *watchedTransport) Close() error {
	if t.established.Load() {
		select {
		case t.lost <- struct{}{}:
		default: // already signaled
		}
	}
	return t.Transport.Close() //nolint:wrapcheck // plain decorator
}

// connectTimeout is short, because a SYN that is lost while the router boots
// must not cost the whole timeout.
const connectTimeout = 5 * time.Second

func NewNetconf(urls []string, user, pwd string, timeout time.Duration) *Netconf {
	return &Netconf{
		urls:    urls,
		timeout: timeout,
		lost:    make(chan struct{}, 1),
		sshConfig: &ssh.ClientConfig{
			Timeout: connectTimeout,
			User:    user,
			Auth: []ssh.AuthMethod{
				ssh.Password(pwd),
			},
			// InsecureIgnoreHostKey is acceptable here because the NETCONF target is a
			// locally managed network device reachable only within the cluster's trust
			// boundary. Host-key verification would require pre-distributing known-hosts
			// for each device and is not operationally feasible in this environment.
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec
		},
	}
}

func (nc *Netconf) Open(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, nc.timeout)
	defer cancel()

	if nc.session != nil {
		nc.session.Close(ctx)
		nc.session = nil
	}

	for _, url := range nc.urls {
		transport, err := ncssh.Dial(ctx, "tcp", url, nc.sshConfig)
		if err != nil {
			fmt.Println(err)
			continue
		}

		watched := &watchedTransport{Transport: transport, lost: nc.lost}
		nc.transport = watched
		nc.session, err = netconf.NewSession(watched)
		if err != nil {
			return fmt.Errorf("failed to open netconf session on %s: %w", url, err)
		}
		nc.opens++
		watched.established.Store(true)

		return nil
	}

	return fmt.Errorf("all CRA URLs failed due to connection issues")
}

// stallGrace is the extra time for a reply that has started before the timeout.
const stallGrace = time.Second

// exec runs one request on the current session within the timeout. The library
// applies the context only until a reply starts, then it reads without a limit.
// Closing the transport ends a reply that stops in the middle.
func (nc *Netconf) exec(ctx context.Context, req, rep any) error {
	ctx, cancel := context.WithTimeout(ctx, nc.timeout)
	defer cancel()

	transport := nc.transport
	deadline, _ := ctx.Deadline()
	stalled := time.AfterFunc(time.Until(deadline)+stallGrace, func() { _ = transport.Close() })

	err := nc.session.Exec(ctx, req, rep)
	if !stalled.Stop() && err != nil {
		return fmt.Errorf("reply stopped in the middle: %w", context.DeadlineExceeded)
	}
	return err //nolint:wrapcheck // the callers wrap it
}

func (nc *Netconf) Send(ctx context.Context, req, rep any) error {
	if nc.session == nil {
		if err := nc.Open(ctx); err != nil {
			return fmt.Errorf("failed to open netconf session: %w", err)
		}
	}

	for i := 0; i < 2; i++ {
		var err error

		start := time.Now()
		err = nc.exec(ctx, req, rep)

		if err == nil {
			return nil
		}

		if errors.Is(err, context.DeadlineExceeded) && time.Since(start) >= min(nc.timeout, minSilence) {
			// The router may be gone without closing the connection. The next
			// request opens a new session instead of waiting here again.
			nc.drop(ctx)
		}

		if !errors.Is(err, io.EOF) && !errors.Is(err, netconf.ErrClosed) {
			return fmt.Errorf("netconf request failed with: %w", err)
		}

		if i == 0 {
			if err := nc.Open(ctx); err != nil {
				return fmt.Errorf("failed to re-open netconf session: %w", err)
			}
		}
	}

	if nc.session != nil {
		nc.session.Close(ctx)
		nc.session = nil
	}

	return fmt.Errorf("all netconf request sending attempts failed")
}

// minSilence is how long a request must wait before a timeout says something
// about the router. A metrics scrape may send its last request with almost no
// time left; that must not end a healthy session.
const minSilence = 5 * time.Second

// drop closes a session that no longer answers.
func (nc *Netconf) drop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	nc.session.Close(ctx)
	nc.session = nil
}

func (nc *Netconf) Get(ctx context.Context, ds Datastore, filter string) ([]byte, error) {
	filter = strings.Join(strings.Fields(filter), " ")
	req := GetData{
		XmlnsDatastoreAttr: "urn:ietf:params:xml:ns:yang:ietf-datastores",
		Datastore:          "ds:" + ds,
		Filter:             filter,
	}

	var rep GetDataReply
	if err := nc.Send(ctx, &req, &rep); err != nil {
		return []byte{}, fmt.Errorf("failed to get netconf ds=%s filter=%s: %w", ds, filter, err)
	}

	return rep.Data.Payload, nil
}

func (nc *Netconf) GetUnmarshal(ctx context.Context, ds Datastore, filter string, out any) error {
	data, err := nc.Get(ctx, ds, filter)
	if err != nil {
		return err
	}

	if err := xml.Unmarshal(data, out); err != nil {
		return fmt.Errorf("failed to un-marshal netconf data (%d bytes): %w", len(data), err)
	}

	return nil
}

func (nc *Netconf) Edit(
	ctx context.Context,
	ds Datastore,
	op Operation,
	data any,
) error {
	req := EditData{
		XmlnsBaseAttr:      "urn:ietf:params:xml:ns:netconf:base:1.0",
		XmlnsDatastoreAttr: "urn:ietf:params:xml:ns:yang:ietf-datastores",
		Datastore:          "ds:" + ds,
		Operation:          op,
	}

	switch v := data.(type) {
	case string:
		req.Data = struct {
			Inner []byte `xml:",innerxml"`
		}{
			Inner: []byte(v),
		}
	case []byte:
		req.Data = struct {
			Inner []byte `xml:",innerxml"`
		}{
			Inner: v,
		}
	default:
		req.Data = struct {
			Inner any `xml:"config"`
		}{
			Inner: data,
		}
	}

	var rep rpc.OkReply
	if err := nc.Send(ctx, &req, &rep); err != nil {
		return fmt.Errorf("failed to edit netconf: %w", err)
	}

	return nil
}

func (nc *Netconf) Commit(ctx context.Context) error {
	var rep rpc.OkReply
	var req rpc.Commit

	if err := nc.Send(ctx, &req, &rep); err != nil {
		return fmt.Errorf("failed to commit netconf: %w", err)
	}

	return nil
}

// commitOnce commits on the current session and never re-opens it: a commit
// retried in a new session could commit a candidate that lacks the edits of
// the old one. lost reports that the session closed; the commit outcome is
// then unknown and the session is dropped so that the next request opens a
// new one. A commit without an answer also drops the session, but fails.
func (nc *Netconf) commitOnce(ctx context.Context) (lost bool, err error) {
	if nc.session == nil {
		return true, nil
	}

	var rep rpc.OkReply
	err = nc.exec(ctx, &rpc.Commit{}, &rep)
	if errors.Is(err, io.EOF) || errors.Is(err, netconf.ErrClosed) {
		nc.session.Close(ctx)
		nc.session = nil
		return true, nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		nc.drop(ctx)
	}
	if err != nil {
		return false, fmt.Errorf("failed to commit netconf: %w", err)
	}
	return false, nil
}

func (nc *Netconf) RPC(ctx context.Context, req, out any) error {
	var rep RPCReply
	if err := nc.Send(ctx, req, &rep); err != nil {
		return fmt.Errorf("failed to send netconf rpc: %w", err)
	}

	buf := bytes.Buffer{}
	buf.WriteString("<wrap>")
	buf.Write(rep.Body)

	refresh := rep.Refresh
	status := rep.Status
	isLong := len(refresh) > 0 && len(status) > 0

	//nolint:mnd
	for isLong && rep.Exit != nil {
		time.Sleep(50 * time.Millisecond)

		rep = RPCReply{}
		if err := nc.Send(ctx, &refresh, &rep); err != nil {
			return fmt.Errorf("failed to refresh netconf rpc: %w", err)
		}

		rep = RPCReply{}
		if err := nc.Send(ctx, &status, &rep); err != nil {
			return fmt.Errorf("failed to get status of netconf rpc: %w", err)
		}

		buf.Write(rep.Body)
	}

	buf.WriteString("</wrap>")

	if err := xml.Unmarshal(buf.Bytes(), out); err != nil {
		return fmt.Errorf("failed to unmarshal netconf rpc: %w", err)
	}

	return nil
}
