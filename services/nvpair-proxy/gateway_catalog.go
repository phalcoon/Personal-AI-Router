// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"nvpair-shared/gateway"
)

var catalogOrder = gateway.DefaultOrder()

type catalogPolicyKey struct{}

type gatewayProbes struct {
	mu      sync.Mutex
	results map[string]gatewayProbe
}
type gatewayProbe struct {
	at time.Time
	up bool
}

// Only check endpoints that passed PAIR's ordinary candidate and trust gates.
// A sleeping load-on-request engine need not have a listening socket yet.
func (p *gatewayProbes) reachable(ctx context.Context, c candidate) bool {
	if c.onDemand {
		return true
	}
	addr := c.url.Host
	p.mu.Lock()
	prior := p.results[addr]
	p.mu.Unlock()
	if time.Since(prior.at) < 3*time.Second {
		return prior.up
	}
	conn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "tcp", addr)
	if err == nil {
		_ = conn.Close()
	}
	if ctx.Err() == nil {
		p.mu.Lock()
		if p.results == nil || len(p.results) > 1024 {
			p.results = make(map[string]gatewayProbe)
		}
		p.results[addr] = gatewayProbe{at: time.Now(), up: err == nil}
		p.mu.Unlock()
	}
	return err == nil
}

func (g *managedGateway) inventory(ctx context.Context) []gateway.Inventory {
	var sources []gateway.Inventory
	var targets []candidate
	for _, engine := range catalogOrder {
		f := g.owner.facadeFor(engine)
		if f == nil {
			continue
		}
		for _, c := range f.resolveCandidates("") {
			sources = append(sources, gateway.Inventory{Engine: engine, Node: c.id, Models: c.catalogModels})
			targets = append(targets, c)
		}
	}
	var wg sync.WaitGroup
	for i, c := range targets {
		wg.Go(func() {
			if !g.probes.reachable(ctx, c) {
				sources[i].Models = nil
			}
		})
	}
	wg.Wait()
	return sources
}

func (g *managedGateway) serveCatalog(w http.ResponseWriter, r *http.Request, app gateway.Application) {
	received := time.Now()
	policy, ok := r.Context().Value(catalogPolicyKey{}).(gateway.Policy)
	if !ok {
		writeIngressError(w, 403, "model", "model access denied")
		return
	}
	inventory := g.inventory(r.Context())
	catalog := policy.Catalog(app, inventory)
	if r.Method == http.MethodGet {
		if !slices.ContainsFunc(inventory, func(i gateway.Inventory) bool { return i.Models != nil }) {
			writeIngressError(w, 503, "inventory", "model inventory unavailable")
			return
		}
		ids := make([]string, 0, len(catalog))
		for id := range catalog {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		data := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			data = append(data, map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "pair"})
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
		return
	}
	body, name, err := bufferBodyAndModel(r, false)
	if errors.Is(err, errBodyTooLarge) {
		writeIngressError(w, 413, "body", "request too large")
		return
	}
	// Resolve public permissions before translating. Reject ambiguous JSON before
	// it can be normalized by decoding and re-encoding the model field.
	members := catalog[name]
	if err != nil || !validGatewayModel(body, name) || (len(members) == 0 && !policy.AllowsPublicName(app, name)) {
		writeIngressError(w, 403, "model", "model access denied")
		return
	}
	if len(members) == 0 {
		w.Header().Set("Retry-After", "5")
		writeIngressError(w, http.StatusServiceUnavailable, "unavailable", "model temporarily unavailable")
		return
	}
	plan := newGatewayPlan(g, policy, app, name, members)
	plan.received = received
	plan.body = body
	defer plan.release()
	f, owners := plan.next(r)
	if f == nil {
		writeIngressError(w, 503, "engine", "no compatible engine available")
		return
	}
	// Authorize only this public ID at admission. The plan restricts each
	// subsequent dispatch to an exact native member of this authorized set.
	app.Scope = "selected"
	app.Models = []string{name}
	ctx := context.WithValue(r.Context(), applicationKey{}, app)
	plan.initial = owners
	f.handleHTTP(w, r.WithContext(context.WithValue(ctx, gatewayPlanKey{}, plan)))
}
