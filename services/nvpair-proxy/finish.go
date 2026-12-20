// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Claims cover the gap between gateway admission and the next live sample.
// Counts overlap with the execution node, so use the larger count, never a sum.
type finishScheduler struct {
	auto                 autoStore
	benchmarkApps        []string
	admission            sync.Mutex
	profiles             []routeProfile
	mu                   sync.Mutex
	claims               map[*finishClaim]bool
	sequence             uint64
	raceLimit            int
	racing               bool
	races, secondaryWins uint64
	lastQueue            time.Time
	bursts               map[burstKey]burstCost
}
type finishClaim struct {
	node, engine, model string
	tokens              float64
	prefill             float64
	ticket              uint64
	waiting             bool
	started             time.Time
}
type finishOption struct {
	facade    *facade
	candidate candidate
	live      servingCapacity
	profile   routeProfile
}

func (p *gatewayPlan) release() {
	if p.claim == nil {
		return
	}
	s := &p.g.scheduler
	s.mu.Lock()
	p.endRaceLocked(false)
	delete(s.claims, p.claim)
	p.claim = nil
	s.mu.Unlock()
}

// Forecast one completion on the same basis on every engine. Occupied
// slots count once even when both a local reservation and a live probe see them.
func (o finishOption) estimate(tokens float64, s *finishScheduler, now time.Time, ticket uint64, prefill float64) (float64, bool) {
	c, b := o.live, o.profile
	if c.Slots < 1 || b.NoMemory {
		return math.Inf(1), true
	}
	count, total := 0, 0.0
	queued, promptWork := 0, 0.0
	switching := false
	var oldest time.Time
	for claim := range s.claims {
		if claim.node != o.candidate.id || claim.engine != b.Engine {
			continue
		}
		if claim.waiting && claim.ticket >= ticket {
			continue
		}
		if claim.waiting {
			queued++
		} else {
			count++
		}
		switching = switching || claim.model != b.Model
		promptWork += claim.prefill
		total += claim.tokens
		if !claim.waiting && (oldest.IsZero() || claim.started.Before(oldest)) {
			oldest = claim.started
		}
	}
	jobs := max(count, c.Outstanding) + queued
	switching = switching || (c.Outstanding > 0 && c.Loaded != "" && c.Loaded != b.Model)
	sample := b.Warm
	if b.Full != nil && b.FullSlots == c.Slots && jobs+1 >= c.Slots {
		sample = *b.Full
	}
	typical := tokens
	if count+queued > 0 {
		typical = total / float64(count+queued)
	}
	service := sample.TimeToFirstTokenSeconds.Median + (typical-1)/sample.DecodeTokensPerSecond.Median
	if b.RecentTokens > 0 && jobs >= c.Slots {
		service = max(service, b.RecentSeconds*min(1, typical/b.RecentTokens))
	}
	if count+queued > 0 {
		service += promptWork / float64(count+queued)
	}
	wait := 0.0
	if waves := jobs / c.Slots; waves > 0 {
		wait = (float64(waves) - .5) * service
		if count >= c.Slots && !oldest.IsZero() {
			age := max(0, now.Sub(oldest).Seconds())
			wait = float64(waves-1)*service + max(service-age, service/2)
			if age > service {
				wait = max(wait, age/2)
			}
		}
	}
	if switching {
		wait = max(wait, service)
	}
	if c.Loaded != b.Model {
		// A model transition must drain the current batch even if slots remain.
		sample = b.Cold
	}
	return wait + prefill + sample.TimeToFirstTokenSeconds.Median + (tokens-1)/sample.DecodeTokensPerSecond.Median, switching || jobs >= c.Slots
}

func (p *gatewayPlan) choose(options []finishOption, limit int) int {
	s := &p.g.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ticket == 0 {
		s.sequence++
		p.ticket = s.sequence
	}
	expected := 96.0
	// Share recent measured burst sizes across gateways and use the same
	// prediction for every candidate, including the first reserved slot.
	var recent []float64
	var variant string
	for _, o := range options {
		// Automatic profiles inherit the gateway's authorized alias membership.
		if o.profile.Variant != "automatic" && variant == "" {
			variant = o.profile.Variant
		}
		if o.profile.Model == "" || (o.profile.Variant != "automatic" && o.profile.Variant != variant) {
			return -1
		}
		if o.profile.RecentTokens > 0 {
			recent = append(recent, o.profile.RecentTokens)
		}
	}
	if len(recent) > 0 {
		slices.Sort(recent)
		expected = recent[len(recent)/2]
	}
	if limit > 0 {
		expected = min(expected, float64(limit))
	}
	now := time.Now()
	best, finish := -1, math.Inf(1)
	waiting := false
	for i, o := range options {
		// JSON bytes include tool schemas and escaping. They are not tokens.
		if limit >= o.profile.ContextTokens {
			continue
		}
		eta, blocked := o.estimate(expected, s, now, p.ticket, o.profile.prefill(p.prompt))
		slog.Debug("route estimate", "engine", o.profile.Engine, "warm", o.live.Loaded == o.profile.Model,
			"slots", o.live.Slots, "outstanding", o.live.Outstanding, "tokens", expected,
			"memoryBlocked", o.profile.NoMemory, "seconds", math.Round(eta*100)/100)
		if eta < finish {
			best, finish = i, eta
			waiting = blocked
		}
	}
	if best >= 0 {
		o := options[best]
		if p.claim == nil || p.claim.node != o.candidate.id || p.claim.engine != o.profile.Engine || p.claim.waiting != waiting {
			slog.Info("route selected", "engine", o.profile.Engine, "waiting", waiting, "seconds", math.Round(finish*100)/100)
		}
		delete(s.claims, p.claim)
		p.claim = &finishClaim{node: o.candidate.id, engine: o.profile.Engine, model: o.profile.Model, tokens: expected, started: now,
			waiting: waiting, ticket: p.ticket, prefill: o.profile.prefill(p.prompt)}
		if s.claims == nil {
			s.claims = make(map[*finishClaim]bool)
		}
		s.claims[p.claim] = true
		if waiting {
			s.lastQueue = now
		} else if p.streamChat && len(p.tried) == 0 && s.raceLimit > 0 && !s.racing && now.Sub(s.lastQueue) < 3*time.Second {
			p.reserveSpare(options, best, limit, now)
		}
	}
	return best
}

func (p *gatewayPlan) outputLimit() (int, bool) {
	if p.parsed {
		return p.limit, true
	}
	var bounds struct {
		Max                                                     int  `json:"max_tokens"`
		Completion                                              int  `json:"max_completion_tokens"`
		Output                                                  int  `json:"max_output_tokens"`
		Stream                                                  bool `json:"stream"`
		Messages, Prompt, Input, Instructions, Tools, Functions json.RawMessage
	}
	if json.Unmarshal(p.body, &bounds) != nil {
		return 0, false
	}
	p.prompt = promptEstimate(bounds.Messages, bounds.Prompt, bounds.Input, bounds.Instructions, bounds.Tools, bounds.Functions)
	p.streamChat = bounds.Stream
	p.limit, p.parsed = max(bounds.Max, bounds.Completion, bounds.Output), true
	return p.limit, true
}

func (p *gatewayPlan) fastest(r *http.Request) (*facade, candidate, bool) {
	if len(p.models) == 0 {
		return nil, candidate{}, false
	}
	switch r.URL.Path {
	case "/v1/chat/completions", "/v1/completions", "/v1/responses":
	default:
		return nil, candidate{}, false
	}
	limit, valid := p.outputLimit()
	p.streamChat = p.streamChat && r.URL.Path == "/v1/chat/completions"
	if !valid {
		return nil, candidate{}, false
	}
	var options []finishOption
	for _, engine := range p.order {
		if len(p.models[engine]) == 0 {
			continue
		}
		f := p.g.owner.facadeFor(engine)
		if f == nil || !isInferenceRequest(f.profile, r.Method, r.URL.Path) {
			continue
		}
		for _, c := range f.resolveCandidates("") {
			for _, model := range p.models[engine] {
				if p.tried[gatewayAttempt{engine, c.id, model}] || !slices.Contains(c.catalogModels, model) {
					continue
				}
				c.gatewayModel = model
				options = append(options, finishOption{facade: f, candidate: c})
			}
		}
	}
	if len(options) == 0 {
		return nil, candidate{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 550*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := range options {
		wg.Go(func() { options[i].probe(ctx) })
	}
	wg.Wait()
	options = slices.DeleteFunc(options, func(o finishOption) bool {
		if o.profile.Model != "" {
			return false
		}
		slog.Debug("route unmeasured", "engine", o.facade.profile.Name, "slots", o.live.Slots)
		return true
	})
	if r.Context().Err() != nil || !p.current() {
		return nil, candidate{}, false
	}
	if len(options) > 0 {
		p.measured = true
	}
	best := p.choose(options, limit)
	p.more = len(options) > 1
	if best < 0 {
		return nil, candidate{}, false
	}
	return options[best].facade, options[best].candidate, true
}
