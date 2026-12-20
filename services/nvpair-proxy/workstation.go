// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"nvpair-shared/modelrequest"
	"nvpair-shared/noderec"
)

type studioInventory struct {
	Models []struct {
		Key                string
		Type, Architecture string
		Size               int64 `json:"size_bytes"`
		Quantization       any
		Instances          []struct {
			ID     string
			Config struct {
				Parallel int
				Context  int    `json:"context_length"`
				Batch    int    `json:"eval_batch_size"`
				Flash    bool   `json:"flash_attention"`
				Offload  any    `json:"gpu_offload"`
				KV       bool   `json:"offload_kv_cache_to_gpu"`
				MTP      bool   `json:"speculative_draft_mtp"`
				Draft    string `json:"speculative_draft_model"`
				Experts  int    `json:"num_experts"`
			}
		} `json:"loaded_instances"`
	}
}

// Profile memory is measured in MiB. Unified memory is represented once as
// RAM. Device memory is compared on the configured adapter, never pooled.
type memoryNeed struct {
	RAM, VRAM uint64
	GPU       int
}
type memoryFree struct {
	ram uint64
	gpu []uint64
}

func (m memoryFree) fits(n memoryNeed) bool {
	return n.RAM <= m.ram && (n.VRAM == 0 || (n.GPU >= 0 && n.GPU < len(m.gpu) && n.VRAM <= m.gpu[n.GPU]))
}
func (f *facade) freeMemory(ctx context.Context) (memoryFree, bool) {
	var n noderec.NodeInfo
	if capacityRead(ctx, f.host.plainHTTPTransport(), fmt.Sprintf("http://127.0.0.1:%d/v1/node-info", noderec.SRVPort), &n) != nil || n.HostUUID != f.host.mesh.NodeUUID() || !n.TelemetryValid || n.MSSince < 0 || n.MSSince > 4000 || n.Memory == nil || n.Memory.TotalBytes == 0 || n.Memory.TotalBytes < n.Memory.UsedBytes {
		return memoryFree{}, false
	}
	m := memoryFree{ram: (n.Memory.TotalBytes - n.Memory.UsedBytes) >> 20}
	for _, g := range n.GPUs {
		// Unified memory is already included in RAM. Preserve device indexes.
		if g.VramBytes == n.Memory.TotalBytes && g.VramUsedBytes == n.Memory.UsedBytes {
			m.gpu = append(m.gpu, 0)
			continue
		}
		m.gpu = append(m.gpu, (g.VramBytes-min(g.VramBytes, g.VramUsedBytes))>>20)
	}
	return m, true
}

type eviction struct {
	facade  *facade
	profile routeProfile
}

func reclaimPlan(free memoryFree, need memoryNeed, idle []eviction) ([]eviction, bool) {
	if free.fits(need) {
		return nil, true
	}
	free.gpu = slices.Clone(free.gpu)
	var plan []eviction
	for _, item := range idle {
		n := item.profile.Memory
		helpsGPU := need.VRAM > 0 && need.GPU == n.GPU && n.GPU >= 0 && n.GPU < len(free.gpu) && free.gpu[n.GPU] < need.VRAM && n.VRAM > 0
		if !helpsGPU && (free.ram >= need.RAM || n.RAM == 0) {
			continue
		}
		free.ram += n.RAM
		if helpsGPU {
			free.gpu[n.GPU] += n.VRAM
		}
		plan = append(plan, item)
		if free.fits(need) {
			return plan, true
		}
	}
	return nil, false
}

func (f *facade) reclaimable(ctx context.Context, c servingCapacity) []eviction {
	var items []eviction
	collect := func(owner *facade, cap servingCapacity) {
		if cap.Outstanding != 0 || cap.Slots == 0 {
			return
		}
		for _, p := range cap.Profiles {
			if slices.Contains(cap.Residents, p.Model) {
				items = append(items, eviction{owner, p})
			}
		}
	}
	collect(f, c)
	for _, other := range f.host.enabledFacades() {
		if other != f {
			collect(other, other.engineCapacity(ctx))
		}
	}
	return items
}
func (f *facade) assessMemory(ctx context.Context, c *servingCapacity) {
	var free memoryFree
	var idle []eviction
	checked := false
	for i, p := range c.Profiles {
		if slices.Contains(c.Residents, p.Model) || p.Memory == (memoryNeed{}) {
			continue
		}
		if !checked {
			var ok bool
			free, ok = f.freeMemory(ctx)
			if !ok {
				return
			}
			checked = true
		}
		if free.fits(p.Memory) {
			continue
		}
		if idle == nil {
			idle = f.reclaimable(ctx, *c)
		}
		_, fits := reclaimPlan(free, p.Memory, idle)
		c.Profiles[i].NoMemory = !fits
	}
}

// Claim the same exclusion used by idle expiry. Engine manager independently
// rechecks the resident model before acting. Never evict an active request.
func (v eviction) unload(ctx context.Context) bool {
	f := v.facade
	live := f.engineCapacity(ctx)
	if live.Outstanding != 0 || !slices.Contains(live.Residents, v.profile.Model) {
		return false
	}
	f.idle.mu.Lock()
	if f.idle.active != 0 || f.idle.unloading != nil || f.idle.probe != nil {
		f.idle.mu.Unlock()
		return false
	}
	f.idle.unloading = make(chan struct{})
	f.idle.mu.Unlock()
	defer f.idle.finish()
	f.invalidatePreparedModel()
	return f.modelOperation(ctx, v.profile.Model, true) == nil
}

type memoryTransport struct {
	next    http.RoundTripper
	f       *facade
	profile routeProfile
}

func (f *facade) guardMemory(next http.RoundTripper, model string) http.RoundTripper {
	for _, p := range f.host.managed.scheduler.currentProfiles(f.profile.Name) {
		if p.Engine == f.profile.Name && p.Model == model {
			if tracked, ok := next.(idleTransport); ok {
				next = tracked.next
			}
			return memoryTransport{next, f, p}
		}
	}
	return next
}
func (t memoryTransport) admit(ctx context.Context) bool {
	f, p := t.f, t.profile
	if p.Memory == (memoryNeed{}) {
		return true
	}
	c := f.engineCapacity(ctx)
	if c.Slots == 0 {
		return false
	}
	if slices.Contains(c.Residents, p.Model) {
		return true
	}
	free, ok := f.freeMemory(ctx)
	if !ok || free.fits(p.Memory) {
		return true
	}
	plan, ok := reclaimPlan(free, p.Memory, f.reclaimable(ctx, c))
	if !ok {
		return false
	}
	for _, v := range plan {
		if !v.unload(ctx) {
			return false
		}
	}
	// Memory counters update asynchronously after an unload.
	until := time.NewTimer(6 * time.Second)
	defer until.Stop()
	for {
		if free, ok := f.freeMemory(ctx); ok && free.fits(p.Memory) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-until.C:
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}
func (t memoryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(r.Context(), modelrequest.Budget)
	defer cancel()
	release, err := t.f.residency.acquire(ctx, t.profile.Model)
	if err != nil {
		return nil, err
	}
	s := &t.f.host.managed.scheduler
	s.admission.Lock()
	if !t.admit(ctx) {
		s.admission.Unlock()
		release()
		if r.Body != nil {
			r.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":"model capacity unavailable"}`)), Request: r}, nil
	}
	done, err := t.f.idle.begin(ctx)
	s.admission.Unlock()
	if err != nil {
		release()
		return nil, err
	}
	finish := sync.OnceFunc(func() { done(); release() })
	res, err := t.next.RoundTrip(r)
	if err != nil {
		finish()
		return nil, err
	}
	res.Body = &modelResponseBody{ReadCloser: res.Body, release: finish}
	return res, nil
}
