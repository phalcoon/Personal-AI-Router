// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func sampleEvent(t testing.TB, kind string, n int) []byte {
	t.Helper()
	rates := make([]float64, n)
	rates[0] = 120.5
	data, err := json.Marshal(map[string]any{
		"engine":       map[string]string{"model": "fixture"},
		"live":         map[string]any{"state": "generating", "tok_s": 42.5, "prefill_tok_s_mean": 150, "slots": map[string]int{"total": 4, "active": 2}},
		"experts_map":  map[string]any{"kind": kind, "tier": make([]int, n), "routed": rates},
		"conversation": "private-chat", "requests": []string{"private-output"}})
	require.NoError(t, err)
	return data
}

func TestActivity_ReportsQueueDepthSeparatelyFromBusySlots(t *testing.T) {
	f := projectBasalt([]byte(`{"live":{"state":"generating","slots":{"total":4,"active":4},"queued":4}}`))
	require.NotNil(t, f)
	require.Equal(t, 4, *f.Busy)
	require.Equal(t, 4, *f.Queued)
	empty := projectBasalt([]byte(`{"live":{"state":"idle","slots":{"total":4,"active":0,"queue_depth":0}}}`))
	require.NotNil(t, empty.Queued)
	require.Zero(t, *empty.Queued)
	require.Nil(t, projectBasalt(sampleEvent(t, "experts", 576)).Queued)
}

func TestActivity_ProjectsRoutingWithoutContent(t *testing.T) {
	f := projectBasalt(sampleEvent(t, "experts", 576))
	require.NotNil(t, f)
	require.Equal(t, "experts", f.Kind)
	require.Equal(t, 120.5, f.Rates[0])
	require.Equal(t, 2, *f.Busy)
	require.Equal(t, 42.5, *f.Decode)
	data, err := json.Marshal(f)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private-")
}
func TestActivity_DensePlacementHasNoRouting(t *testing.T) {
	f := projectBasalt(sampleEvent(t, "weights", 576))
	require.Equal(t, "weights", f.Kind)
	require.Len(t, f.Tiers, 576)
	require.Empty(t, f.Rates)
}
func TestActivity_IncompleteMapFallsBackToInference(t *testing.T) {
	require.Equal(t, "inference", projectBasalt(sampleEvent(t, "experts", 577)).Kind)
}
func TestActivity_RejectsUnknownStates(t *testing.T) {
	require.Nil(t, projectBasalt([]byte(`{"live":{"state":"private-message"}}`)))
}
func TestActivity_SharesStreamAndStopsOnCancel(t *testing.T) {
	var connections atomic.Int32
	event := sampleEvent(t, "experts", 576)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", event)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var f activityFeed
	port := server.Listener.Addr().(*net.TCPAddr).Port
	require.Eventually(t, func() bool { return f.read(ctx, port) != nil }, time.Second, 10*time.Millisecond)
	require.NotNil(t, f.read(ctx, port))
	require.EqualValues(t, 1, connections.Load())
	cancel()
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.port == 0 && f.last == nil }, time.Second, 10*time.Millisecond)
}
func TestActivity_RebindExpiresPreviousStream(t *testing.T) {
	f := activityFeed{port: 8000, last: projectBasalt(sampleEvent(t, "experts", 576)), until: time.Now().Add(time.Second)}
	require.Nil(t, f.read(t.Context(), 8001))
	require.True(t, f.until.IsZero())
}

func TestActivity_LoadingDropsPreviousMap(t *testing.T) {
	f := projectBasalt([]byte(`{"live":{"state":"loading","tok_s":41},"experts_map":{"kind":"experts","routed":[1]}}`))
	require.NotNil(t, f)
	require.Equal(t, "loading", f.State)
	require.Empty(t, f.Rates)
	require.Nil(t, f.Decode)
}

func TestActivity_LiveBasalt(t *testing.T) {
	if os.Getenv("PAIR_TEST_ACTIVITY_PORT") == "" {
		t.Skip("optional local Basalt")
	}
	port, err := strconv.Atoi(os.Getenv("PAIR_TEST_ACTIVITY_PORT"))
	require.NoError(t, err)
	var f activityFeed
	require.Eventually(t, func() bool { return f.read(t.Context(), port) != nil }, 5*time.Second, 100*time.Millisecond)
	for range 6 {
		a := f.read(t.Context(), port)
		require.NotNil(t, a)
		t.Logf("phase=%s mode=%s cells=%d", a.State, a.Kind, len(a.Tiers))
		time.Sleep(time.Second)
	}
}
func BenchmarkActivityProjection(b *testing.B) {
	raw := sampleEvent(b, "experts", 576)
	b.ResetTimer()
	for range b.N {
		projectBasalt(raw)
	}
}
