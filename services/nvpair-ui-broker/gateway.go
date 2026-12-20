// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"nvpair-shared/appdir"
	"nvpair-shared/clustertrust"
	settings "nvpair-shared/enginesettings"
	"nvpair-shared/gateway"
	"nvpair-shared/noderec"
	"nvpair-shared/usage"
)

// The local file is a high-water mark, never proof of current authorization.
// Only a successful pinned exchange refreshes a replica's in-memory lease.
type gatewayRecord struct {
	Node      string           `json:"node"`
	Policy    gateway.Policy   `json:"policy"`
	Principal string           `json:"principal"`
	Pin       string           `json:"pin"`
	Listener  gateway.Listener `json:"listener"`
	Revision  uint64           `json:"revision"`
}

type gatewayCoordinator struct {
	mu        sync.Mutex
	path      string
	loaded    bool
	record    gatewayRecord
	confirmed time.Time
	report    gateway.Report
	problem   string
}

func (g *gatewayCoordinator) load(node string) error {
	if g.loaded {
		return nil
	}
	if node == "" {
		return errors.New("gateway needs a stable node identity")
	}
	if g.path == "" {
		dir, err := appdir.Path("lan-gateway")
		if err != nil {
			return err
		}
		g.path = filepath.Join(dir, "managed.json")
	}
	r := gatewayRecord{Node: node, Listener: gateway.Listener{Protocol: "https"}}
	data, err := os.ReadFile(g.path)
	if err == nil {
		if json.Unmarshal(data, &r) != nil {
			return errors.New("invalid gateway configuration")
		}
		if r.Policy.Version == 2 || (r.Policy.Version == 1 && len(r.Policy.Aliases) == 0 && len(r.Policy.Hidden) == 0) {
			r.Policy.EngineOrder = gateway.DefaultOrder()
			r.Policy.Version = 3
		}
		if r.Policy.Version == 3 {
			r.Policy.Retention = usage.Retention{Days: usage.Default()}
			r.Policy.Version = gateway.Version
		}
		if r.Node != node || r.Policy.Validate() != nil || r.Policy.Authority != node && (r.Principal == "" || r.Pin == "") {
			return errors.New("gateway policy invalid or belongs to another node")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot read gateway configuration")
	}
	g.record = r
	g.loaded = true
	return nil
}

func (g *gatewayCoordinator) commit(r gatewayRecord) error {
	if err := gateway.Save(g.path, r); err != nil {
		return errors.New("cannot persist gateway settings")
	}
	g.record = r
	return nil
}

func (g *gatewayCoordinator) remaining(now time.Time) int64 {
	if g.record.Node == g.record.Policy.Authority {
		return gateway.Grace.Milliseconds()
	}
	if g.confirmed.IsZero() || now.Before(g.confirmed) {
		return 0
	}
	return max(0, (gateway.Grace - now.Sub(g.confirmed)).Milliseconds())
}

func (g *gatewayCoordinator) status() gateway.Status {
	r := g.record
	return gateway.Status{Inventory: g.report.Inventory, Policy: r.Policy.Public(), Listener: r.Listener, LocalRevision: r.Revision, Online: g.report.Online, Legacy: g.report.Legacy, Fresh: g.remaining(time.Now()) > 0, Expires: g.report.Expires, Certificate: g.report.Certificate, Problem: g.problem}
}

func (b *Broker) publishGateway(ctx context.Context, retire bool) error {
	g := &b.gatewayState
	r := g.record
	u := gateway.Update{Policy: r.Policy, Listener: r.Listener, Revision: r.Revision, Principal: r.Principal, Pin: r.Pin, RemainingMS: g.remaining(time.Now()), Retire: retire}
	var worker *proxyProcess
	for _, profile := range engineProxyProfiles {
		if worker = b.engineProxyHandle(profile); worker != nil {
			break
		}
	}
	data, rpcErr, err := worker.Call(ctx, "gateway/update", settingsJSON(u))
	if err != nil {
		return errors.New("gateway proxy unavailable")
	}
	if rpcErr != nil {
		return errors.New(rpcErr.Message)
	}
	var report gateway.Report
	if json.Unmarshal(data, &report) != nil {
		return errors.New("invalid proxy acknowledgement")
	}
	g.report = report
	return nil
}

func (b *Broker) gatewayRemote(ctx context.Context, node string, c gateway.Command) (gateway.Status, error) {
	var out gateway.Status
	c.Target = ""
	err := b.settingsWorkerCall(ctx, "engine:remote-gateway-settings", settings.Request{NodeID: node, Gateway: &c}, &out)
	return out, err
}

func (b *Broker) gatewayPin(node string) (string, string) {
	if b.relayDir == nil {
		return "", ""
	}
	mesh := clustertrust.Open(b.clusterDir)
	for _, peer := range b.relayDir.Snapshot(noderec.ServiceEngineControl) {
		if peer.HostUUID == node && peer.Trusted && peer.IdentityVerification == noderec.IdentityPinned {
			return peer.ClusterUUID, mesh.PeerRecordID(peer.ClusterUUID)
		}
	}
	return "", ""
}

// accept rejects rollbacks even after a process restart. The peer binding is
// checked both before and after the mTLS exchange by syncGateway.
func (g *gatewayCoordinator) accept(p gateway.Policy, authority, principal, pin string, started time.Time) error {
	r := g.record
	if p.Validate() != nil || p.Authority != authority || principal == "" || pin == "" {
		return errors.New("untrusted or incompatible gateway authority")
	}
	if r.Policy.Authority != "" && (r.Policy.Authority != authority || r.Principal != principal || r.Pin != pin || r.Policy.Epoch != p.Epoch || p.Revision < r.Policy.Revision) {
		g.confirmed = time.Time{}
		return errors.New("authority identity or policy changed unexpectedly")
	}
	if p.Revision != r.Policy.Revision {
		r.Policy = p
		r.Principal = principal
		r.Pin = pin
		if err := g.commit(r); err != nil {
			g.confirmed = time.Time{}
			return err
		}
	} else {
		g.record.Policy = p
	}
	g.confirmed = started
	return nil
}

func (b *Broker) syncGateway(ctx context.Context, c gateway.Command) (string, error) {
	g := &b.gatewayState
	r := g.record
	authority := r.Policy.Authority
	if authority == "" {
		authority = c.Authority
	}
	principal, pin := b.gatewayPin(authority)
	if r.Principal != "" && clustertrust.Open(b.clusterDir).PeerRecordID(r.Principal) != r.Pin {
		g.confirmed = time.Time{}
		return "", errors.New("gateway authority is no longer paired")
	}
	if pin == "" {
		return "", errors.New("gateway authority offline")
	}
	if r.Policy.Authority != "" && (r.Principal != principal || r.Pin != pin) {
		g.confirmed = time.Time{}
		return "", errors.New("gateway authority pin changed")
	}
	started := time.Now()
	c.Used = g.report.Used
	out, err := b.gatewayRemote(ctx, authority, c)
	if err != nil {
		return "", err
	}
	if _, current := b.gatewayPin(authority); current != pin {
		g.confirmed = time.Time{}
		return "", errors.New("authority changed during synchronization")
	}
	if err := g.accept(out.Policy, authority, principal, pin, started); err != nil {
		g.confirmed = time.Time{}
		return "", err
	}
	if r.Policy.Retention != g.record.Policy.Retention {
		b.applyRetention(g.record.Policy.Retention)
	}
	return out.Secret, nil
}

func (b *Broker) refreshGateway(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		b.refreshGatewayOnce(ctx)
	}
}

func (b *Broker) refreshGatewayOnce(ctx context.Context) {
	g := &b.gatewayState
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.load(b.nodeID) != nil || g.record.Policy.Authority == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	g.problem = ""
	if g.record.Policy.Authority != b.nodeID {
		if _, err := b.syncGateway(ctx, gateway.Command{Action: "snapshot", Authority: g.record.Policy.Authority}); err != nil {
			g.problem = "Authority unavailable. Access expires 60 seconds after the last verified update."
		}
	} else {
		b.mergeGatewayUsage(g.report.Used)
	}
	if err := b.publishGateway(ctx, false); err != nil {
		g.problem = err.Error()
		g.report.Online = false
	}
}

func (b *Broker) mergeGatewayUsage(used map[string]int64) {
	g := &b.gatewayState
	next := g.record
	next.Policy.Apps = append([]gateway.Application{}, next.Policy.Apps...)
	if next.Policy.MergeUsage(used, time.Now()) {
		if err := g.commit(next); err != nil {
			g.problem = err.Error()
		}
	}
}

func (b *Broker) gatewayPeer(ctx context.Context, c gateway.Command, caller string) (gateway.Status, error) {
	if caller == "" || b.authorizeSettingsCallerLocked(caller) != nil {
		return gateway.Status{}, errors.New("unpaired gateway caller")
	}
	if c.Action == "activity" {
		return gateway.Status{Activity: b.basaltSample()}, nil
	}
	if c.Action == "usagePage" {
		return b.usagePage(c)
	}
	c.Target = ""
	return b.manageGateway(ctx, c, caller)
}

func (b *Broker) manageGateway(ctx context.Context, c gateway.Command, caller string) (gateway.Status, error) {
	g := &b.gatewayState
	g.mu.Lock()
	defer g.mu.Unlock()
	var empty gateway.Status
	if err := g.load(b.nodeID); err != nil {
		return empty, err
	}
	if caller != "" && b.authorizeSettingsCallerLocked(caller) != nil {
		return empty, errors.New("gateway caller removed")
	}
	r := g.record
	authority := r.Policy.Authority
	if c.Action == "invalidate" {
		if caller == "" || caller != r.Principal || r.Policy.Epoch != c.Epoch || authority != c.Authority {
			return empty, errors.New("invalid policy sender")
		}
		if c.Revision > r.Policy.Revision {
			g.confirmed = time.Time{}
			_ = b.publishGateway(ctx, false)
			go b.refreshGatewayOnce(context.Background())
		}
		return empty, nil
	}
	switch c.Action {
	case "usage":
		if caller != "" || c.Query == nil || b.usage == nil || b.workloads == nil {
			return empty, errors.New("usage unavailable")
		}
		jobs := b.workloads.ActiveSnapshot()
		report, err := b.usage.report(*c.Query, jobs, usageNow())
		out := g.status()
		out.Report = &report
		return out, err
	case "previewRetention":
		if caller != "" || authority == "" || c.Authority != authority || c.Revision != r.Policy.Revision || c.Epoch != r.Policy.Epoch || c.Retention == nil || !c.Retention.Valid() || b.usage == nil || b.workloads == nil {
			return empty, errors.New("refresh settings before previewing retention")
		}
		now := usageNow()
		next := r.Policy.Retention.Change(*c.Retention, now)
		counts := b.usage.prune(next, now, true)
		removed, err := b.workloads.Retain(next, true)
		counts.Detail = max(counts.Detail, len(removed))
		out := g.status()
		out.Preview = &counts
		return out, err
	case "status":
		if authority == "" {
			_ = b.publishGateway(ctx, false)
		}
		return g.status(), nil
	case "listener", "retire":
		if authority == "" {
			return empty, errors.New("choose the policy authority first")
		}
		if c.Revision != r.Revision {
			return empty, errors.New("listener settings changed, refresh and retry")
		}
		if c.Action == "retire" {
			if err := b.publishGateway(ctx, true); err != nil {
				return empty, err
			}
			return g.status(), nil
		}
		if c.Listener.Enabled && g.remaining(time.Now()) == 0 {
			return empty, errors.New("refresh the authority policy before enabling")
		}
		next := r
		next.Listener = c.Listener
		next.Revision++
		// Stage the durable write first. A refused bind keeps the existing socket.
		if err := g.commit(next); err != nil {
			return empty, err
		}
		if err := b.publishGateway(ctx, false); err != nil {
			r.Revision = next.Revision + 1
			if restore := g.commit(r); restore != nil {
				return empty, restore
			}
			return empty, err
		}
		g.problem = ""
		return g.status(), nil
	case "connect":
		if authority != "" && authority != c.Authority {
			return empty, errors.New("authority already configured")
		}
		if c.Authority == "" {
			return empty, errors.New("select an authority")
		}
		if c.Authority == b.nodeID {
			if authority == "" {
				r.Policy = gateway.New(b.nodeID)
				if err := g.commit(r); err != nil {
					return empty, err
				}
			}
		} else {
			if caller != "" {
				return empty, errors.New("no forwarding through a peer")
			}
			if _, err := b.syncGateway(ctx, c); err != nil {
				return empty, err
			}
		}
	case "snapshot", "create", "edit", "rotate", "disable", "enable", "revoke", "alias", "deleteAlias", "show", "hide", "priority", "retention":
		if authority == "" || c.Authority != authority {
			return empty, errors.New("unknown policy authority")
		}
	default:
		return empty, errors.New("unknown gateway command")
	}
	secret := ""
	if authority == b.nodeID {
		if caller != "" {
			b.mergeGatewayUsage(c.Used)
		}
		if c.Action != "snapshot" && c.Action != "connect" {
			if c.Action == "alias" {
				for _, source := range g.report.Inventory {
					for _, model := range source.Models {
						if model == c.Name && !slices.Contains(c.Members, gateway.Member{Engine: source.Engine, Model: model}) {
							return empty, errors.New("alias conflicts with an installed model")
						}
					}
				}
			}
			next, key, err := g.record.Policy.Change(c)
			if err != nil {
				return empty, err
			}
			r = g.record
			r.Policy = next
			if err := g.commit(r); err != nil {
				return empty, err
			}
			if c.Action == "retention" {
				b.applyRetention(next.Retention)
			}
			secret = key
			go b.invalidateGateways(next)
		}
	} else if c.Action != "connect" {
		if caller != "" {
			return empty, errors.New("only the authority serves policy requests")
		}
		var err error
		secret, err = b.syncGateway(ctx, c)
		if err != nil {
			_ = b.publishGateway(ctx, false)
			return empty, err
		}
	}
	g.problem = ""
	if err := b.publishGateway(ctx, false); err != nil {
		g.problem = err.Error()
		g.report.Online = false
	}
	out := g.status()
	if caller != "" {
		out.Policy = g.record.Policy
		// The replica reads inventory from its own proxy. Never replicate
		// availability or turn a remote snapshot into a cache of live owners.
		out.Inventory = nil
	}
	out.Secret = secret
	return out, nil
}

func (b *Broker) invalidateGateways(p gateway.Policy) {
	if b.relayDir == nil {
		return
	}
	for _, n := range b.relayDir.Snapshot(noderec.ServiceEngineControl) {
		if !n.Trusted || n.IdentityVerification != noderec.IdentityPinned {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_, _ = b.gatewayRemote(ctx, n.HostUUID, gateway.Command{Action: "invalidate", Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision})
		}()
	}
}

func (b *Broker) handleGateway(msg *Message) {
	var c gateway.Command
	if json.Unmarshal(msg.Params, &c) != nil {
		_ = b.codec.RespondError(msg.ID, -32602, "invalid gateway command")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	c.Used = nil
	if c.Action == "connect" && c.Authority == "self" {
		c.Authority = b.nodeID
	}
	var out gateway.Status
	var err error
	if c.Action == "benchmarks" && c.Target == "" {
		var worker *proxyProcess
		for _, profile := range engineProxyProfiles {
			if worker = b.engineProxyHandle(profile); worker != nil {
				break
			}
		}
		data, rpcErr, callErr := worker.Call(ctx, "gateway/benchmarks", json.RawMessage("{}"))
		var report gateway.BenchmarkReport
		if callErr != nil || rpcErr != nil || json.Unmarshal(data, &report) != nil || report.Rows == nil {
			err = errors.New("benchmark report unavailable")
		} else {
			out = gateway.Status{Listener: gateway.Listener{Protocol: "https"}, Benchmarks: &report}
		}
	} else if c.Action == "activity" {
		out, err = b.activityStatus(ctx, c.Target)
	} else if c.Target != "" && c.Target != b.nodeID {
		switch c.Action {
		case "status", "listener", "retire":
			out, err = b.gatewayRemote(ctx, c.Target, c)
		default:
			err = errors.New("this operation requires the local broker")
		}
	} else {
		out, err = b.manageGateway(ctx, c, "")
	}
	if err != nil {
		_ = b.codec.RespondError(msg.ID, -32000, err.Error())
		return
	}
	out.Policy = out.Policy.Public()
	_ = b.codec.Respond(msg.ID, out)
}
