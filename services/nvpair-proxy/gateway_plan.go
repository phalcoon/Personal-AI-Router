// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"slices"
	"time"

	"nvpair-shared/gateway"
)

type gatewayPlanKey struct{}
type gatewayAttempt struct{ engine, node, model string }

// A plan lives on one request goroutine. It never widens the permissions or
// discovers additional model identities after the request was admitted.
type gatewayPlan struct {
	received             time.Time
	g                    *managedGateway
	revision             uint64
	epoch, keyID, public string
	measured             bool
	order                []string
	models               map[string][]string
	tried                map[gatewayAttempt]bool
	initial              []candidate
	body                 []byte
	more                 bool
	claim                *finishClaim
	ticket               uint64
	prompt               float64
	limit                int
	parsed               bool
	streamChat           bool
	spare                *finishOption
	spareClaim           *finishClaim
}

func newGatewayPlan(g *managedGateway, p gateway.Policy, a gateway.Application, name string, members []gateway.Member) *gatewayPlan {
	plan := &gatewayPlan{g: g, revision: p.Revision, epoch: p.Epoch, keyID: a.KeyID, public: name, order: p.EngineOrder, models: map[string][]string{}, tried: map[gatewayAttempt]bool{}}
	for _, m := range members {
		plan.models[m.Engine] = append(plan.models[m.Engine], m.Model)
	}
	for _, ids := range plan.models {
		slices.Sort(ids)
	}
	return plan
}

func (p *gatewayPlan) current() bool {
	g := p.g
	g.mu.Lock()
	defer g.mu.Unlock()
	u := g.current
	if !u.Listener.Enabled || !time.Now().Before(g.deadline) || u.Policy.Epoch != p.epoch || u.Policy.Revision != p.revision {
		return false
	}
	if u.Principal != "" {
		g.owner.mesh.Refresh()
		if u.Pin == "" || g.owner.mesh.PeerRecordID(u.Principal) != u.Pin {
			return false
		}
	}
	return slices.ContainsFunc(u.Policy.Apps, func(a gateway.Application) bool { return a.KeyID == p.keyID && a.State == "enabled" })
}

// Supply the scheduler one engine at a time, with at most one candidate
// per node. Re-resolve after a failure so removed owners cannot be replayed.
func (p *gatewayPlan) next(r *http.Request) (*facade, []candidate) {
	p.release()
	p.more = false
	if r.Context().Err() != nil || !p.current() {
		return nil, nil
	}
	if f, c, ok := p.fastest(r); ok {
		return f, []candidate{c}
	}
	// Never bypass a measured capacity rejection via the priority fallback.
	if p.measured {
		return nil, nil
	}
	for i, engine := range p.order {
		if len(p.models[engine]) == 0 {
			continue
		}
		f := p.g.owner.facadeFor(engine)
		if f == nil || !isInferenceRequest(f.profile, r.Method, r.URL.Path) {
			continue
		}
		var owners []candidate
		for _, c := range f.resolveCandidates("") {
			for _, model := range p.models[engine] {
				if p.tried[gatewayAttempt{engine, c.id, model}] || !slices.Contains(c.catalogModels, model) {
					continue
				}
				if c.gatewayModel != "" {
					p.more = true
					break
				}
				if !p.g.probes.reachable(r.Context(), c) {
					break
				}
				c.gatewayModel = model
			}
			if c.gatewayModel != "" {
				owners = append(owners, c)
			}
		}
		if len(owners) > 0 {
			p.more = p.more || len(owners) > 1 || slices.ContainsFunc(p.order[i+1:], func(id string) bool {
				if len(p.models[id]) == 0 {
					return false
				}
				other := p.g.owner.facadeFor(id)
				return other != nil && isInferenceRequest(other.profile, r.Method, r.URL.Path)
			})
			return f, owners
		}
	}
	return nil, nil
}
