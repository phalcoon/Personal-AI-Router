// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"log/slog"
	"net/http"
	"nvpair-shared/modelrequest"
	"slices"
	"sync"
	"time"
)

// Each serving facade owns its clock. Hold admission across queued work,
// cold startup and the last response byte, including requests from peers.
type idleTracker struct {
	mu        sync.Mutex
	active    int
	last      time.Time
	loaded    []string
	unloading chan struct{}
	probe     context.CancelFunc
}

func (i *idleTracker) begin(ctx context.Context) (func(), error) {
	for {
		i.mu.Lock()
		done := i.unloading
		if done == nil {
			if i.probe != nil {
				i.probe()
			}
			i.active++
			i.mu.Unlock()
			return sync.OnceFunc(func() {
				i.mu.Lock()
				i.active--
				i.last = time.Now()
				i.mu.Unlock()
			}), nil
		}
		i.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
	}
}

func (i *idleTracker) claim(check modelrequest.IdleInventory, now time.Time) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.unloading != nil || i.probe != nil {
		return false
	}
	slices.Sort(check.Loaded)
	if !slices.Equal(i.loaded, check.Loaded) || check.Minutes <= 0 {
		i.loaded = slices.Clone(check.Loaded)
		i.last = now
		return false
	}
	if i.active != 0 || len(i.loaded) == 0 || now.Sub(i.last) < time.Duration(check.Minutes)*time.Minute {
		return false
	}
	i.unloading = make(chan struct{})
	return true
}

func (i *idleTracker) finish() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.last = time.Now()
	close(i.unloading)
	i.unloading = nil
}

func (f *facade) checkIdle(check modelrequest.IdleInventory) {
	if !f.idle.claim(check, time.Now()) {
		return
	}
	f.invalidatePreparedModel()
	go func() {
		defer f.idle.finish()
		ctx, cancel := context.WithTimeout(context.Background(), modelrequest.Budget)
		defer cancel()
		for _, model := range check.Loaded {
			if err := f.modelOperation(ctx, model, true); err != nil {
				slog.Warn("idle unload failed", "engine", check.Engine, "error", err)
				return
			}
		}
	}()
}

type idleTransport struct {
	next http.RoundTripper
	idle *idleTracker
}

func (t idleTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	release, err := t.idle.begin(r.Context())
	if err != nil {
		return nil, err
	}
	response, err := t.next.RoundTrip(r)
	if err != nil {
		release()
		return nil, err
	}
	response.Body = &modelResponseBody{ReadCloser: response.Body, release: release}
	return response, nil
}
