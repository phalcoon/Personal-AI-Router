// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"nvpair-shared/gateway"
	"nvpair-shared/noderec"
	"nvpair-shared/usage"
)

func (b *Broker) startUsage(ctx context.Context, path string) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	now := usageNow()
	b.usage = openUsage(path, b.nodeID, now)
	g := &b.gatewayState
	g.mu.Lock()
	r := usage.Retention{Days: usage.Default()}
	if err := g.load(b.nodeID); err != nil {
		b.usage.issue = true
		r = b.usage.file.Retention
	} else if g.record.Policy.Authority != "" {
		r = g.record.Policy.Retention
	}
	g.mu.Unlock()
	// Recover any local completions saved after the most recent summary flush.
	for _, raw := range b.workloads.Snapshot() {
		b.usage.record(raw, now)
	}
	b.applyRetention(r)
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			g.mu.Lock()
			policy := g.record.Policy
			if policy.Authority != "" {
				r = policy.Retention
			}
			b.applyRetention(r)
			g.mu.Unlock()
			if policy.Authority != "" {
				b.syncUsage(ctx, policy)
			}
		}
	}()
	return func() { cancel(); <-done; b.flushUsage() }
}
func (b *Broker) flushUsage() {
	if b.usage != nil {
		if err := b.usage.flush(); err != nil {
			slog.Warn("usage history write failed")
		}
	}
}
func (b *Broker) applyRetention(r usage.Retention) {
	if b.usage == nil {
		return
	}
	now := usageNow()
	b.usage.prune(r, now, false)
	b.flushUsage()
	if b.workloads == nil {
		return
	}
	expired, err := b.workloads.Retain(r, false)
	if err != nil {
		slog.Warn("Jobs retention update failed")
	}
	for _, key := range expired {
		params, _ := json.Marshal(map[string]string{"originatedFrom": key.Origin, "workloadId": key.ID})
		b.emitWorkloadEvent("workloads:remove", params)
	}
}

func (b *Broker) recordUsage(params json.RawMessage) {
	var env struct {
		Info json.RawMessage `json:"workloadInfo"`
	}
	if json.Unmarshal(params, &env) == nil {
		if b.usage.record(env.Info, usageNow()) {
			// With detail off there is no Jobs snapshot to recover from.
			b.usage.mu.Lock()
			immediate := b.usage.file.Retention.Detail == 0
			b.usage.mu.Unlock()
			if immediate {
				b.flushUsage()
			}
		}
	}
}
func (b *Broker) expiredJob(params json.RawMessage) json.RawMessage {
	var env struct {
		Info struct {
			ID, OriginatedFrom, State string
			CompletedAt               int64
		} `json:"workloadInfo"`
	}
	if json.Unmarshal(params, &env) != nil {
		return nil
	}
	w := env.Info
	if w.State != "completed" && w.State != "failed" && w.State != "cancelled" {
		return nil
	}
	if !b.workloads.Expired(w.CompletedAt) {
		return nil
	}
	raw, _ := json.Marshal(map[string]string{"originatedFrom": w.OriginatedFrom, "workloadId": w.ID})
	return raw
}

func (b *Broker) syncUsage(ctx context.Context, p gateway.Policy) {
	if b.relayDir == nil || b.usage == nil {
		return
	}
	for _, peer := range b.relayDir.Snapshot(noderec.ServiceEngineControl) {
		if peer.HostUUID == b.nodeID || !peer.Trusted || peer.IdentityVerification != noderec.IdentityPinned {
			continue
		}
		b.pullUsage(ctx, p, peer.HostUUID)
	}
	b.flushUsage()
}
func (b *Broker) pullUsage(ctx context.Context, p gateway.Policy, node string) {
	principal, pin := b.gatewayPin(node)
	if pin == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for range 8 {
		cursor := b.usage.cursor(node)
		out, err := b.gatewayRemote(ctx, node, gateway.Command{Action: "usagePage", Epoch: p.Epoch, Revision: p.Revision, Authority: p.Authority, Cursor: &cursor})
		if err != nil || out.Page == nil {
			return
		}
		if id, current := b.gatewayPin(node); current != pin || id != principal {
			return
		}
		g := &b.gatewayState
		g.mu.Lock()
		if g.record.Policy.Revision != p.Revision || g.record.Policy.Epoch != p.Epoch || g.remaining(time.Now()) == 0 {
			g.mu.Unlock()
			return
		}
		err = b.usage.merge(node, cursor, *out.Page, usageNow())
		g.mu.Unlock()
		if err != nil || !out.Page.More {
			return
		}
	}
}

// The peer control channel is pinned. This endpoint only returns the local
// origin's aggregates, never another node's rows or the authority's verifiers.
func (b *Broker) usagePage(c gateway.Command) (gateway.Status, error) {
	g := &b.gatewayState
	if !g.mu.TryLock() {
		return gateway.Status{}, errors.New("gateway busy")
	}
	defer g.mu.Unlock()
	p := g.record.Policy
	if b.usage == nil || c.Cursor == nil || p.Epoch == "" || p.Authority != c.Authority || p.Epoch != c.Epoch || p.Revision != c.Revision || g.remaining(time.Now()) == 0 {
		return gateway.Status{}, errors.New("usage policy not synchronized")
	}
	page := b.usage.page(*c.Cursor, usageNow())
	return gateway.Status{Page: &page}, nil
}
