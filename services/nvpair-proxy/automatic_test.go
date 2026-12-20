// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutomatic_FirstResidentEntersSchedulingAndRefreshes(t *testing.T) {
	prof, _ := profileFor("lmstudio")
	f := testProxy(prof, NewDiscovery(), prof.FacadePort).soleFacade()
	t.Cleanup(f.host.closeIdleTransports)
	var calls, window, active, peak atomic.Int32
	var loaded atomic.Bool
	window.Store(4096)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/models" {
			instances := "[]"
			if loaded.Load() {
				instances = fmt.Sprintf(`[{"id":"test","config":{"context_length":%d,"parallel":2}}]`, window.Load())
			}
			fmt.Fprintf(w, `{"models":[{"type":"llm","key":"test","loaded_instances":%s}]}`, instances)
			return
		}
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		if calls.Add(1) == 1 {
			time.Sleep(80 * time.Millisecond)
		} // first request slower than the long prompt
		count := active.Add(1)
		defer active.Add(-1)
		if count > peak.Load() {
			peak.Store(count)
		}
		body, _ := io.ReadAll(r.Body)
		input := 64
		if strings.Count(string(body), " tree") > 100 {
			input = 1200
			time.Sleep(55 * time.Millisecond)
		}
		time.Sleep(10 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, "data: "+`{"choices":[{"delta":{"content":"private-string"}}]}`)
		w.(http.Flusher).Flush()
		time.Sleep(12 * time.Millisecond)
		fmt.Fprintln(w, "data: "+`{"choices":[{"delta":{"content":"ok"}}]}`)
		fmt.Fprintf(w, "data: {\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n", input)
	}))
	t.Cleanup(server.Close)
	node := nodeForModel(t, "lmstudio", server.URL, "test")
	require.NoError(t, f.setLocalBackend(localBackend{Host: "127.0.0.1", Port: node.Port, Healthy: true}))
	s := &f.host.managed.scheduler
	path := filepath.Join(t.TempDir(), "bench", "auto.json")
	a := &s.auto
	a.open(path, "node")
	retry := map[burstKey]time.Time{}
	run := func() { a.scan(t.Context(), f, retry) }
	run()
	require.Zero(t, calls.Load())
	loaded.Store(true)
	run()
	run()
	require.EqualValues(t, 8, calls.Load())
	require.EqualValues(t, 2, peak.Load())
	candidates := f.engineCapacity(t.Context()).Profiles
	require.Len(t, candidates, 1)
	p := candidates[0]
	require.Positive(t, p.BenchmarkedAt)
	assert.True(t, p.valid("node", "lmstudio"))
	assert.True(t, p.ColdEstimated)
	assert.Positive(t, p.PromptTokensPerSecond)
	assert.Equal(t, 2, p.FullSlots)
	require.NotNil(t, p.Full)
	key := burstKey{"lmstudio", "test"}
	a.learn(observation{key: key, cold: true, measurement: measurement{6, 44, 64}, memory: memoryNeed{RAM: 512}})
	a.learn(observation{key: key, measurement: measurement{.1, 50, 65}})
	require.NoError(t, a.save())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "private-string")
	assert.NotContains(t, string(data), "forest")
	var restarted finishScheduler
	restarted.auto.open(path, "node")
	got := restarted.currentProfiles("lmstudio")
	require.Len(t, got, 1)
	assert.Equal(t, p.BenchmarkedAt, got[0].BenchmarkedAt)
	assert.False(t, got[0].ColdEstimated)
	assert.Equal(t, 6., got[0].Cold.TimeToFirstTokenSeconds.Median)
	assert.EqualValues(t, 512, got[0].Memory.RAM)
	assert.Equal(t, 4, got[0].Warm.Samples)
	window.Store(8192)
	run()
	require.EqualValues(t, 16, calls.Load())
	assert.Equal(t, 8192, s.currentProfiles("lmstudio")[0].ContextTokens)
	assert.True(t, s.currentProfiles("lmstudio")[0].ColdEstimated)
}

func TestAutomatic_ForegroundCancelsProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	i := idleTracker{probe: cancel}
	release, err := i.begin(t.Context())
	require.NoError(t, err)
	defer release()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.Equal(t, memoryNeed{RAM: 100, GPU: 1, VRAM: 900}, memoryDelta(memoryFree{500, []uint64{50, 1000}}, memoryFree{400, []uint64{100, 100}}))
}
