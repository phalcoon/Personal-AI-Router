// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

func (a *autoStore) scan(ctx context.Context, f *facade, retry map[burstKey]time.Time) {
	check, stop := context.WithTimeout(ctx, 2*time.Second)
	c := f.engineCapacity(check)
	stop()
	if c.Outstanding != 0 || c.Slots < 1 {
		return
	}
	for model := range c.configs {
		k := burstKey{f.profile.Name, model}
		if time.Now().Before(retry[k]) {
			continue
		}
		check, stop := context.WithTimeout(ctx, 2*time.Second)
		cfg := f.configuration(check, c, model)
		stop()
		if cfg.context < 512 {
			for _, p := range c.Profiles {
				if p.Model == model {
					cfg.context = p.ContextTokens
				}
			}
		}
		if cfg.context < 512 {
			continue
		}
		prior := a.records[k]
		if prior.Fingerprint == cfg.fingerprint && prior.Profile.valid(a.owner, k.engine) && prior.Pairs >= 3 && prior.Profile.BenchmarkedAt > 0 {
			continue
		}
		if prior.Fingerprint != "" && prior.Fingerprint != cfg.fingerprint {
			// A changed instance must not inherit the previous placement's rates.
			prior = autoProfile{}
			a.put(k, prior)
		} else if prior.Fingerprint == "" && prior.Profile.Cold.Samples == 0 {
			for _, p := range c.Profiles {
				if p.Model == model {
					prior.Profile = p
					break
				}
			}
		}
		if e, ok := a.calibrate(ctx, f, k, cfg, prior); ok {
			a.put(k, e)
			delete(retry, k)
		} else if ctx.Err() == nil {
			retry[k] = time.Now().Add(time.Minute)
		}
		return
	}
}

// Probes run serially per node and never call the model loader. A client
// arriving on the same node cancels this context before preparation.
func (a *autoStore) calibrate(parent context.Context, f *facade, k burstKey, cfg loadConfig, prior autoProfile) (autoProfile, bool) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	var held []*idleTracker
	defer func() {
		for _, i := range held {
			i.mu.Lock()
			i.probe = nil
			i.mu.Unlock()
		}
	}()
	for _, other := range f.host.enabledFacades() {
		i := &other.idle
		i.mu.Lock()
		if i.probe != nil || i.active != 0 || i.unloading != nil || (!i.last.IsZero() && time.Since(i.last) < 5*time.Second) {
			i.mu.Unlock()
			return autoProfile{}, false
		}
		i.probe = cancel
		held = append(held, i)
		i.mu.Unlock()
	}
	backend := f.currentLocalBackend()
	current := func() bool {
		live := f.engineCapacity(ctx)
		return ctx.Err() == nil && backend.Healthy && f.currentLocalBackend() == backend && live.Outstanding == 0 && slices.Contains(live.Residents, k.model) && f.configuration(ctx, live, k.model).fingerprint == cfg.fingerprint
	}
	if !current() {
		return autoProfile{}, false
	}
	// Device clocks and kernel initialization often penalize the first
	// short request. Take independent medians so one outlier cannot turn
	// a near-zero TTFT difference into a huge prompt processing rate.
	var times, rates, inputs, slopes []float64
	for range 3 {
		short, ok := f.probeChat(ctx, k.model, 32)
		if !ok || !current() {
			return autoProfile{}, false
		}
		long, ok := f.probeChat(ctx, k.model, min(4096, cfg.context/3))
		if !ok || long.input <= short.input || !current() {
			return autoProfile{}, false
		}
		times = append(times, short.first)
		rates = append(rates, short.rate)
		inputs = append(inputs, short.input)
		slopes = append(slopes, (long.first-short.first)/(long.input-short.input))
	}
	for _, values := range [][]float64{times, rates, inputs, slopes} {
		slices.Sort(values)
	}
	if slopes[1] <= 0 {
		return autoProfile{}, false
	}
	p := routeProfile{Engine: k.engine, Model: k.model, NodeUUID: a.owner, Variant: "automatic", ContextTokens: cfg.context, PromptTokens: medianValue{inputs[1]}, PromptTokensPerSecond: 1 / slopes[1], Warm: sample(times[1], rates[1], 3)}
	old := prior.Profile
	if old.Variant != "" {
		p.Variant = old.Variant
	}
	p.Memory = old.Memory
	if old.Cold.Samples > 0 {
		p.ColdEstimated = old.ColdEstimated
		p.Cold = old.Cold
		if old.Model == "" {
			p.Cold.TimeToFirstTokenSeconds.Median = max(times[1], old.Cold.TimeToFirstTokenSeconds.Median-p.prefill(old.PromptTokens.Median))
		}
	} else {
		// Explicit provisional load cost at 1 GiB/s until the first cold stream.
		p.ColdEstimated = true
		p.Cold = sample(times[1]+max(1, float64(cfg.size)/(1<<30)), rates[1], 1)
	}
	if cfg.slots > 1 && cfg.slots <= 8 {
		batch := make([]measurement, cfg.slots)
		var wg sync.WaitGroup
		for i := range batch {
			wg.Go(func() { batch[i], _ = f.probeChat(ctx, k.model, 32) })
		}
		wg.Wait()
		var first, rates []float64
		for _, v := range batch {
			if v.rate <= 0 {
				return autoProfile{}, false
			}
			first = append(first, v.first)
			rates = append(rates, v.rate)
		}
		slices.Sort(first)
		slices.Sort(rates)
		mid := len(batch) / 2
		full := sample(first[mid], rates[mid], len(batch))
		p.FullSlots = cfg.slots
		p.Full = &full
	}
	if !p.valid(a.owner, k.engine) || !current() {
		return autoProfile{}, false
	}
	p.BenchmarkedAt = time.Now().UnixMilli()
	return autoProfile{Fingerprint: cfg.fingerprint, Profile: p, Learned: prior.Learned, Pairs: 3}, true
}

func (f *facade) probeChat(ctx context.Context, model string, words int) (measurement, bool) {
	target, ok := f.localBackendTarget()
	if !ok || ctx.Err() != nil {
		return measurement{}, false
	}
	// Distinct prefixes prevent a shared cached prompt from dominating prefill.
	prompt := fmt.Sprintf("%d\n%s\nWrite a detailed 200 word description of a forest at sunrise.", time.Now().UnixNano(), strings.Repeat(" tree", words))
	data, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": prompt}}, "max_tokens": 64, "stream": true, "stream_options": map[string]bool{"include_usage": true}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String()+"/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		return measurement{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	meter := &jobMeter{start: time.Now()}
	res, err := f.host.plainHTTPTransport().RoundTrip(req)
	if err != nil {
		return measurement{}, false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return measurement{}, false
	}
	meter.observe(res)
	n, err := io.Copy(io.Discard, io.LimitReader(res.Body, 2<<20))
	if err != nil || n >= 2<<20 || ctx.Err() != nil {
		return measurement{}, false
	}
	return meter.measurement()
}
