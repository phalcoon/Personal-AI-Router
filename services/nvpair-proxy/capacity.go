// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"

	"syscall"
	"time"
)

// Only the pinned cluster ingress serves this path. No prompts, credentials,
// model files or per-request metrics are transferred between schedulers.
const capacityPath = "/_pair/v1/capacity"

type medianValue struct{ Median float64 }
type timingSample struct {
	Samples                                        int
	TimeToFirstTokenSeconds, DecodeTokensPerSecond medianValue
}
type routeProfile struct {
	BenchmarkedAt                    int64 `json:",omitempty"`
	NodeUUID, Engine, Model, Variant string
	ContextTokens                    int
	Cold, Warm                       timingSample
	PromptTokens                     medianValue
	PromptTokensPerSecond            float64
	FullSlots                        int
	Full                             *timingSample
	Memory                           memoryNeed
	ColdEstimated                    bool `json:",omitempty"`
	NoMemory                         bool
	RecentTokens, RecentSeconds      float64
}

func (p routeProfile) valid(uuid, engine string) bool {
	if p.PromptTokensPerSecond < 0 || p.PromptTokensPerSecond > 1e7 || p.PromptTokens.Median < 0 || p.PromptTokens.Median > float64(p.ContextTokens) {
		return false
	}
	if uuid == "" || p.NodeUUID != uuid || p.Engine != engine || p.ContextTokens <= 0 || p.Model == "" || p.Variant == "" || p.RecentTokens < 0 || p.RecentTokens > 1<<20 || p.RecentSeconds < 0 || p.RecentSeconds > 3600 {
		return false
	}
	samples := []timingSample{p.Cold, p.Warm}
	if p.Full != nil {
		if p.FullSlots < 2 || p.FullSlots > 65536 {
			return false
		}
		samples = append(samples, *p.Full)
	}
	for _, s := range samples {
		if s.Samples <= 0 || s.TimeToFirstTokenSeconds.Median <= 0 || s.TimeToFirstTokenSeconds.Median > 600 || s.DecodeTokensPerSecond.Median < 0.01 || s.DecodeTokensPerSecond.Median > 1e5 {
			return false
		}
	}
	return true
}
func (s *finishScheduler) load(path, uuid string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	var data struct {
		SchemaVersion  int
		Workload       string
		Profiles       []routeProfile
		RaceQueueLimit int
		BenchmarkApps  []string
	}
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&data) != nil || data.SchemaVersion != 1 || data.Workload != "short-prose-v1" {
		return
	}
	for _, p := range data.Profiles {
		if p.valid(uuid, p.Engine) {
			s.profiles = append(s.profiles, p)
		}
	}
	if data.RaceQueueLimit > 0 && data.RaceQueueLimit <= 4 {
		s.raceLimit = data.RaceQueueLimit
	}
	s.benchmarkApps = data.BenchmarkApps
}

type servingCapacity struct {
	configs              map[string]loadConfig
	Races, SecondaryWins uint64 `json:",omitempty"`
	Profiles             []routeProfile
	Loaded               string
	Slots, Outstanding   int
	Residents            []string
}

func capacityRead(ctx context.Context, tr http.RoundTripper, url string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("capacity unavailable")
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(dest)
}
func (f *facade) serveCapacity(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 400*time.Millisecond)
	defer cancel()
	c := f.localCapacity(ctx)
	if c.Slots == 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(c)
}
func (f *facade) localCapacity(ctx context.Context) servingCapacity {
	c := f.engineCapacity(ctx)
	if c.Slots == 0 {
		return c
	}
	s := &f.host.managed.scheduler
	s.mu.Lock()
	c.Races, c.SecondaryWins = s.races, s.secondaryWins
	for i, p := range c.Profiles {
		cost := s.bursts[burstKey{p.Engine, p.Model}]
		c.Profiles[i].RecentTokens = cost.tokens
		c.Profiles[i].RecentSeconds = cost.seconds
	}
	s.mu.Unlock()
	f.assessMemory(ctx, &c)
	return c
}

func (f *facade) engineCapacity(ctx context.Context) servingCapacity {
	var c servingCapacity
	c.Profiles = f.host.managed.scheduler.currentProfiles(f.profile.Name)
	target, ok := f.localBackendTarget()
	if !ok {
		return servingCapacity{}
	}
	f.idle.mu.Lock()
	c.Outstanding = f.idle.active
	unloading := f.idle.unloading != nil
	f.idle.mu.Unlock()
	if unloading {
		return servingCapacity{}
	}
	tr := f.host.plainHTTPTransport()
	switch f.profile.Name {
	case "basalt":
		var metrics struct {
			Engine struct {
				Model                      string
				Context                    int
				Quant, Version, Spec, GPUs any
			}
			Live struct {
				State  string
				Queued int
				Slots  struct {
					Active, Total int
					Depth         int `json:"queue_depth"`
				}
			}
		}
		if capacityRead(ctx, tr, target.String()+"/metrics", &metrics) != nil {
			return servingCapacity{}
		}
		l := metrics.Live
		c.Slots = l.Slots.Total
		c.Outstanding = max(c.Outstanding, l.Slots.Active+max(l.Queued, l.Slots.Depth))
		switch l.State {
		case "ready", "idle", "reading", "generating", "busy", "processing":
			c.Loaded = metrics.Engine.Model
			c.addConfig(c.Loaded, metrics.Engine.Context, c.Slots, 0, metrics.Engine)
		case "unloaded", "asleep", "loading":
			if c.Slots == 0 {
				c.Slots = 1
			}
		default:
			return servingCapacity{}
		}
	case "lmstudio":
		var inv studioInventory
		if capacityRead(ctx, tr, target.String()+"/api/v1/models", &inv) != nil || len(inv.Models) == 0 {
			return servingCapacity{}
		}
		c.Slots = 1
		for _, m := range inv.Models {
			if m.Key == "" || m.Instances == nil {
				return servingCapacity{}
			}
			for _, inst := range m.Instances {
				if inst.ID == "" {
					continue
				}
				c.Residents = append(c.Residents, m.Key)
				c.Loaded = m.Key
				c.Slots = max(c.Slots, inst.Config.Parallel)
				if m.Type == "llm" {
					c.addConfig(m.Key, inst.Config.Context, max(1, inst.Config.Parallel), m.Size, m.Architecture, m.Quantization, inst.Config)
				}
			}
		}
	case "ollama":
		var inv struct {
			Models []struct {
				Name, Digest string
				Size         int64
				Context      int   `json:"context_length"`
				GPU          int64 `json:"size_vram"`
			}
		}
		if capacityRead(ctx, tr, target.String()+"/api/ps", &inv) != nil {
			return servingCapacity{}
		}
		c.Slots = 1
		for _, m := range inv.Models {
			c.Loaded = m.Name
			c.Residents = append(c.Residents, m.Name)
			c.addConfig(m.Name, m.Context, 1, m.Size, m.Digest, m.GPU)
		}
	case "vllm":
		var inv struct {
			Data []struct {
				ID      string
				Context int `json:"max_model_len"`
			}
		}
		if capacityRead(ctx, tr, target.String()+"/v1/models", &inv) != nil || len(inv.Data) != 1 {
			return servingCapacity{}
		}
		c.Slots, c.Loaded = 1, inv.Data[0].ID
		c.addConfig(c.Loaded, inv.Data[0].Context, 1, 0)
	case "ikllama", "llamacpp":
		// A stopped, enabled server can be awakened by model preparation. A
		// timeout or an unexpected response is not evidence of an empty server.
		var health struct {
			Idle       int `json:"slots_idle"`
			Processing int `json:"slots_processing"`
		}
		err := capacityRead(ctx, tr, target.String()+"/health", &health)
		if errors.Is(err, syscall.ECONNREFUSED) && f.currentLocalBackend().LoadOnRequest {
			c.Slots = 1
			return c
		}
		if err != nil {
			return servingCapacity{}
		}
		c.Slots = health.Idle + health.Processing
		c.Outstanding = max(c.Outstanding, health.Processing)
		var models struct {
			Data []struct {
				ID   string
				Meta struct {
					Context int   `json:"n_ctx_train"`
					Size    int64 `json:"size"`
					Quant   int   `json:"ftype"`
				}
			}
		}
		if capacityRead(ctx, tr, target.String()+"/v1/models", &models) != nil || len(models.Data) != 1 {
			return servingCapacity{}
		}
		c.Loaded = models.Data[0].ID
		meta := models.Data[0].Meta
		c.addConfig(c.Loaded, meta.Context, c.Slots, meta.Size, meta.Quant)
	}
	if c.Loaded != "" && len(c.Residents) == 0 {
		c.Residents = []string{c.Loaded}
	}
	return c
}

func (o *finishOption) probe(ctx context.Context) {
	f, c := o.facade, o.candidate
	uuid := c.peerUUID
	if uuid == "" {
		target, ok := f.localBackendTarget()
		if !ok || target.Host != c.url.Host || !c.ownedBackend {
			return
		}
		uuid = f.host.mesh.NodeUUID()
		o.live = f.localCapacity(ctx)
	} else {
		u := *c.url
		if u.Scheme != "https" || !f.host.mesh.HasPin(uuid) {
			return
		}
		u.Path = capacityPath
		var sample servingCapacity
		if capacityRead(ctx, f.host.candidateTransport(c), u.String(), &sample) != nil {
			return
		}
		o.live = sample
	}
	if o.live.Slots < 1 || o.live.Slots > 65536 || o.live.Outstanding < 0 || o.live.Outstanding > 1000000 {
		return
	}
	for _, p := range o.live.Profiles {
		if p.Model == c.gatewayModel && p.valid(uuid, f.profile.Name) {
			o.profile = p
			if slices.Contains(o.live.Residents, p.Model) {
				o.live.Loaded = p.Model
			}
			return
		}
	}
}
