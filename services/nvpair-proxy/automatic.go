// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type loadConfig struct {
	fingerprint    string
	context, slots int
	size           int64
}

func (c *servingCapacity) addConfig(model string, window, slots int, size int64, fields ...any) {
	if model == "" || slots < 1 {
		return
	}
	if c.configs == nil {
		c.configs = make(map[string]loadConfig)
	}
	data, _ := json.Marshal([]any{window, slots, size, fields})
	c.configs[model] = loadConfig{fmt.Sprintf("%x", sha256.Sum256(data)), window, slots, size}
}

// The cache is node-local. Its sole writer is the background worker. Readers
// get value copies (including immutable Full samples) under a short lock.
type autoProfile struct {
	Pairs       int
	Fingerprint string
	Profile     routeProfile
	Learned     int
}
type autoStore struct {
	mu          sync.RWMutex
	records     map[burstKey]autoProfile
	events      chan observation
	owner, path string
	dirty       bool
}

func (a *autoStore) open(path, owner string) {
	a.owner, a.path = owner, path
	a.records = make(map[burstKey]autoProfile)
	a.events = make(chan observation, 128)
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	var entries []autoProfile
	if json.NewDecoder(io.LimitReader(file, 8<<20)).Decode(&entries) != nil {
		return
	}
	for _, entry := range entries {
		p := entry.Profile
		if entry.Fingerprint != "" && p.valid(owner, p.Engine) {
			a.records[burstKey{p.Engine, p.Model}] = entry
		}
	}
}
func (a *autoStore) save() error {
	if !a.dirty {
		return nil
	}
	var entries []autoProfile
	for _, entry := range a.records {
		if entry.Profile.valid(a.owner, entry.Profile.Engine) {
			entries = append(entries, entry)
		}
	}
	dir := filepath.Dir(a.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".automatic-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(entries)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(file.Name(), a.path); err == nil {
		a.dirty = false
	}
	return err
}
func (a *autoStore) put(k burstKey, e autoProfile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.records[k] = e
	a.dirty = true
}
func (s *finishScheduler) currentProfiles(engine string) []routeProfile {
	a := &s.auto
	a.mu.RLock()
	defer a.mu.RUnlock()
	var out []routeProfile
	for _, p := range s.profiles {
		if p.Engine == engine {
			if entry, ok := a.records[burstKey{engine, p.Model}]; !ok || entry.Profile.Cold.Samples > 0 && entry.Fingerprint == "" {
				out = append(out, p)
			}
		}
	}
	for k, e := range a.records {
		if k.engine == engine && e.Profile.valid(a.owner, engine) {
			out = append(out, e.Profile)
		}
	}
	return out
}

func (p *Proxy) startProfiling(ctx context.Context, path string) {
	a := &p.managed.scheduler.auto
	owner := p.mesh.NodeUUID()
	if owner == "" {
		return
	}
	a.open(path, owner)
	go func() {
		timer := time.NewTicker(10 * time.Second)
		defer timer.Stop()
		retry := map[burstKey]time.Time{}
		for {
			select {
			case <-ctx.Done():
				_ = a.save()
				return
			case obs := <-a.events:
				a.learn(obs)
			case <-timer.C:
				for _, f := range p.enabledFacades() {
					if ctx.Err() != nil {
						break
					}
					if f.currentLocalBackend().Healthy {
						a.scan(ctx, f, retry)
					}
				}
				if a.save() != nil {
					slog.Warn("automatic benchmark cache unavailable")
				}
			}
		}
	}()
}

// LM Studio's native inventory omits GPU layer placement. Include the
// matching concrete model defaults in the digest without retaining paths.
func studioDefaults(key string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".lmstudio", ".internal", "user-concrete-model-default-config")
	hash := sha256.New()
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*.json"))
	for _, file := range files {
		name := strings.ToLower(filepath.Base(file))
		if !strings.HasPrefix(name, strings.ToLower(filepath.Base(key))) {
			continue
		}
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		if data, err := os.ReadFile(file); err == nil {
			hash.Write(data)
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
func (f *facade) configuration(ctx context.Context, c servingCapacity, model string) loadConfig {
	cfg := c.configs[model]
	switch f.profile.Name {
	case "lmstudio":
		cfg.fingerprint += studioDefaults(model)
	case "ikllama", "llamacpp":
		if target, ok := f.localBackendTarget(); ok {
			var props struct {
				Settings struct {
					Window int `json:"n_ctx"`
				} `json:"default_generation_settings"`
				Slots  int    `json:"total_slots"`
				File   string `json:"model_path"`
				Layers any    `json:"n_gpu_layers"`
			}
			if capacityRead(ctx, f.host.plainHTTPTransport(), target.String()+"/props", &props) == nil && props.Settings.Window > 0 {
				cfg.context = props.Settings.Window
				if props.Slots > 0 {
					cfg.slots = props.Slots
				}
				cfg.fingerprint += fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(props))))
			}
		}
	}
	return cfg
}

type measurement struct{ first, rate, input float64 }

func (m *jobMeter) measurement() (measurement, bool) {
	d := m.snapshot("")
	if d.FirstTokenMS == nil || d.Input == nil || d.Output == nil || *d.Output < 8 || d.TokensPerSecond == nil {
		return measurement{}, false
	}
	v := measurement{float64(*d.FirstTokenMS) / 1000, *d.TokensPerSecond, float64(*d.Input)}
	return v, v.first > 0 && v.first <= 600 && v.rate >= .01 && v.rate <= 1e5 && v.input > 0
}

type observation struct {
	key burstKey
	measurement
	cold   bool
	memory memoryNeed
}

func (a *autoStore) learn(o observation) {
	e, ok := a.records[o.key]
	if !ok && !o.cold {
		return
	}
	p := &e.Profile
	if o.cold {
		// A first load can precede the first idle pass. Keep its raw TTFT
		// in memory until the prompt processing slope has been measured.
		if e.Fingerprint == "" {
			p.PromptTokens.Median = o.input
		}
		first := math.Max(p.Warm.TimeToFirstTokenSeconds.Median, o.first-p.prefill(o.input))
		if p.ColdEstimated || p.Cold.Samples == 0 {
			p.Cold = sample(first, o.rate, 1)
		} else {
			updateTiming(&p.Cold, first, o.rate)
		}
		p.ColdEstimated = false
		if o.memory != (memoryNeed{}) {
			p.Memory = o.memory
		}
	} else {
		if e.Fingerprint == "" || !p.valid(a.owner, o.key.engine) {
			return
		}
		if o.input > p.PromptTokens.Median+512 && o.first > p.Warm.TimeToFirstTokenSeconds.Median {
			rate := (o.input - p.PromptTokens.Median) / (o.first - p.Warm.TimeToFirstTokenSeconds.Median)
			if rate > 0 && rate <= 1e7 {
				p.PromptTokensPerSecond = blend(p.PromptTokensPerSecond, rate)
			}
		} else if o.input <= p.PromptTokens.Median+128 {
			p.Warm.TimeToFirstTokenSeconds.Median = blend(p.Warm.TimeToFirstTokenSeconds.Median, max(.001, o.first-p.prefill(o.input)))
		}
		p.Warm.DecodeTokensPerSecond.Median = blend(p.Warm.DecodeTokensPerSecond.Median, o.rate)
		p.Warm.Samples++
		if p.ColdEstimated {
			p.Cold.DecodeTokensPerSecond = p.Warm.DecodeTokensPerSecond
		}
	}
	e.Learned++
	a.put(o.key, e)
}
func blend(old, new float64) float64 {
	if old <= 0 {
		return new
	}
	return old*.9 + .1*min(old*2, max(old/2, new))
}
func updateTiming(s *timingSample, first, rate float64) {
	s.Samples++
	s.TimeToFirstTokenSeconds.Median = blend(s.TimeToFirstTokenSeconds.Median, first)
	s.DecodeTokensPerSecond.Median = blend(s.DecodeTokensPerSecond.Median, rate)
}
func sample(first, rate float64, n int) timingSample {
	return timingSample{n, medianValue{first}, medianValue{rate}}
}

type learningTransport struct {
	next  http.RoundTripper
	f     *facade
	model string
}

func (f *facade) observeInference(next http.RoundTripper, model string) http.RoundTripper {
	if f.host.managed.scheduler.auto.events == nil || model == "" {
		return next
	}
	return learningTransport{next, f, model}
}

type measuredBody struct {
	io.ReadCloser
	complete func()
}

func (b *measuredBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	if err == io.EOF && b.complete != nil {
		b.complete()
		b.complete = nil
	}
	return n, err
}
func (t learningTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f := t.f
	if r.URL.Path != "/v1/chat/completions" {
		return t.next.RoundTrip(r)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 250*time.Millisecond)
	c := f.engineCapacity(ctx)
	cold := !slices.Contains(c.Residents, t.model)
	var before memoryFree
	var known bool
	if cold && c.Outstanding == 1 && c.Slots > 0 {
		before, known = f.freeMemory(ctx)
	}
	cancel()
	if c.Outstanding != 1 || c.Slots == 0 {
		return t.next.RoundTrip(r)
	}
	meter := &jobMeter{start: time.Now()}
	res, err := t.next.RoundTrip(r)
	if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return res, err
	}
	meter.observe(res)
	res.Body = &measuredBody{res.Body, func() {
		v, ok := meter.measurement()
		if !ok || r.Context().Err() != nil {
			return
		}
		o := observation{key: burstKey{f.profile.Name, t.model}, measurement: v, cold: cold}
		if known {
			ctx, cancel := context.WithTimeout(r.Context(), 150*time.Millisecond)
			defer cancel()
			if after, ok := f.freeMemory(ctx); ok {
				o.memory = memoryDelta(before, after)
			}
		}
		select {
		case f.host.managed.scheduler.auto.events <- o:
		default:
		}
	}}
	return res, nil
}
func memoryDelta(before, after memoryFree) memoryNeed {
	var n memoryNeed
	if before.ram > after.ram+64 {
		n.RAM = before.ram - after.ram
	}
	for i, v := range before.gpu {
		if i < len(after.gpu) && v > after.gpu[i]+64 && v-after.gpu[i] > n.VRAM {
			n.GPU = i
			n.VRAM = v - after.gpu[i]
		}
	}
	return n
}
