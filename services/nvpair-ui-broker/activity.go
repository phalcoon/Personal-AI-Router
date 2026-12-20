// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"nvpair-shared/gateway"
)

// One shared, demand-driven SSE reader per executing broker. Published frames
// are immutable. Consumers never wait for Basalt on an inference path.
type activityFeed struct {
	mu    sync.Mutex
	last  *gateway.Activity
	port  int
	until time.Time
}

func (b *Broker) activityStatus(ctx context.Context, node string) (gateway.Status, error) {
	var frame *gateway.Activity
	if node == "" || node == b.nodeID {
		frame = b.basaltSample()
	} else {
		principal, pin := b.gatewayPin(node)
		if pin == "" {
			return gateway.Status{}, errors.New("activity unavailable")
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		result, err := b.gatewayRemote(ctx, node, gateway.Command{Action: "activity"})
		id, current := b.gatewayPin(node)
		if err != nil || id != principal || current != pin {
			return gateway.Status{}, errors.New("activity unavailable")
		}
		frame = result.Activity
	}
	// Only send the activity projection to the desktop. No inventory or keys.
	return gateway.Status{Listener: gateway.Listener{Protocol: "https"}, Activity: frame}, nil
}

func (b *Broker) basaltSample() *gateway.Activity {
	profile, ok := engineProxyProfileFor("basalt")
	if !ok {
		return nil
	}
	port := int(b.engineProxy(profile).backendPort.Load())
	ctx := b.getServeCtx()
	if ctx == nil || port < 1 || port > 65535 {
		return nil
	}
	return b.activity.read(ctx, port)
}

func (f *activityFeed) read(parent context.Context, port int) *gateway.Activity {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.port != 0 && f.port != port {
		// A rebind must not keep the previous listener's lease alive.
		f.until = time.Time{}
		return nil
	}
	f.until = now.Add(3500 * time.Millisecond)
	if f.port == 0 {
		f.port = port
		go f.stream(parent, port)
	}
	if f.last == nil || now.UnixMilli()-f.last.Sample > 3000 {
		return nil
	}
	return f.last
}

func (f *activityFeed) stream(parent context.Context, port int) {
	defer func() { f.mu.Lock(); f.port = 0; f.last = nil; f.mu.Unlock() }()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	timeout := time.AfterFunc(4*time.Second, cancel)
	defer timeout.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/state/stream", port), nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return
	}
	scan := bufio.NewScanner(res.Body)
	scan.Buffer(make([]byte, 32768), 512<<10)
	var previous time.Time
	for scan.Scan() {
		now := time.Now()
		f.mu.Lock()
		expired := now.After(f.until)
		f.mu.Unlock()
		if expired {
			return
		}
		raw, ok := bytes.CutPrefix(scan.Bytes(), []byte("data:"))
		if !ok || now.Sub(previous) < 400*time.Millisecond {
			continue
		}
		previous = now
		frame := projectBasalt(raw)
		if frame == nil {
			continue
		}
		timeout.Reset(4 * time.Second)
		frame.Sample = now.UnixMilli()
		f.mu.Lock()
		f.last = frame
		f.mu.Unlock()
	}
}

// Decode only the numeric map, rates, slot counts, model and phase. The
// combined SSE envelope also contains unrelated request and conversation data.
func projectBasalt(raw []byte) *gateway.Activity {
	var v struct {
		Engine struct{ Model string }
		Live   struct {
			State   string
			Decode  *float64 `json:"tok_s"`
			Prefill *float64 `json:"prefill_tok_s_mean"`
			Queued  *int
			Slots   struct {
				Total, Active *int
				Depth         *int `json:"queue_depth"`
			}
		}
		Map struct {
			Kind   string
			Tier   []int
			Routed []float64
		} `json:"experts_map"`
	}
	if json.Unmarshal(raw, &v) != nil || len(v.Engine.Model) > 256 || strings.IndexFunc(v.Engine.Model, unicode.IsControl) >= 0 {
		return nil
	}
	l, m := v.Live, v.Map
	a := &gateway.Activity{Model: v.Engine.Model, State: l.State, Kind: "inference"}
	switch l.State {
	case "unloaded", "asleep", "loading":
		return a
	case "idle", "ready", "generating", "reading", "busy", "processing":
	default:
		return nil
	}
	if l.Decode != nil && *l.Decode >= 0 && l.State == "generating" {
		a.Decode = l.Decode
	}
	if l.Prefill != nil && *l.Prefill >= 0 && (l.State == "reading" || l.State == "generating") {
		a.Prefill = l.Prefill
	}
	if s := l.Slots; s.Total != nil && s.Active != nil && *s.Total >= *s.Active && *s.Active >= 0 && *s.Total <= 65536 {
		a.Slots = s.Total
		a.Busy = s.Active
		depth := l.Queued
		if depth == nil {
			depth = s.Depth
		}
		if depth != nil && *depth >= 0 && *depth <= 65536 {
			a.Queued = depth
		}
	}
	if len(m.Tier) != 576 {
		return a
	}
	for _, t := range m.Tier {
		if t < 0 || t > 3 {
			return a
		}
	}
	switch m.Kind {
	case "weights":
		a.Kind = "weights"
		a.Tiers = m.Tier
	case "experts":
		if len(m.Routed) != 576 {
			return a
		}
		for _, r := range m.Routed {
			if r < 0 || r > 1e12 {
				return a
			}
		}
		a.Kind = "experts"
		a.Rates = m.Routed
		a.Tiers = m.Tier
	}
	return a
}
