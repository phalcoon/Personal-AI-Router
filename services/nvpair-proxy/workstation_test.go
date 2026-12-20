// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReclaim_OnlyUnloadsResidentAfterLastResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/models", r.URL.Path)
		_, err := io.WriteString(w, `{"models":[{"key":"old","loaded_instances":[{"id":"old","config":{"parallel":2}}]}]}`)
		assert.NoError(t, err)
	}))
	defer server.Close()
	f, writer := modelRequestFacade(t, server.URL, "")
	profile, ok := profileFor("lmstudio")
	require.True(t, ok)
	f.profile = profile
	f.host.facades = map[string]*facade{"lmstudio": f}
	require.NoError(t, f.setLocalBackend(localBackend{Engine: "lmstudio", Host: "127.0.0.1", Port: writer.port, Healthy: true}))
	old := routeProfile{Engine: "lmstudio", Model: "old", Memory: memoryNeed{RAM: 20}}
	f.host.managed.scheduler.profiles = []routeProfile{old}
	evict := eviction{f, old}
	release, err := f.idle.begin(t.Context())
	require.NoError(t, err)
	assert.False(t, evict.unload(t.Context()))
	assert.Empty(t, writer.requests)
	release()
	require.True(t, evict.unload(t.Context()))
	require.Len(t, writer.requests, 1)
	request := <-writer.requests
	assert.True(t, request.IdleUnload)
	assert.Equal(t, "old", request.Model)
}

func TestFinishScheduler_QueuesOnAnyEngineWhenItFinishesFirst(t *testing.T) {
	for _, engine := range []string{"basalt", "ikllama", "lmstudio"} {
		t.Run(engine, func(t *testing.T) {
			p := &gatewayPlan{g: &managedGateway{}}
			opts := []finishOption{benchmarkOption(engine, 1, 20, 1, 100), benchmarkOption("peer", 1, 5, 1, 10)}
			opts[0].live.Outstanding = 1
			require.Equal(t, 0, p.choose(opts, 96))
			p.release()
			opts[0].profile.NoMemory = true
			require.Equal(t, 1, p.choose(opts, 96))
			p.release()
			opts[1].profile.NoMemory = true
			assert.Equal(t, -1, p.choose(opts, 96))
		})
	}
}

func TestReclaimPlan_UsesOnlyNeededIdleMemoryOnTheCorrectDevice(t *testing.T) {
	free := memoryFree{ram: 10, gpu: []uint64{3, 20}}
	idle := []eviction{{profile: routeProfile{Memory: memoryNeed{RAM: 5, VRAM: 7}}}}
	plan, ok := reclaimPlan(free, memoryNeed{RAM: 10, VRAM: 3}, idle)
	require.True(t, ok)
	assert.Empty(t, plan)
	plan, ok = reclaimPlan(free, memoryNeed{RAM: 15, VRAM: 10}, idle)
	require.True(t, ok)
	assert.Equal(t, idle, plan)
	_, ok = reclaimPlan(free, memoryNeed{RAM: 15, VRAM: 11}, idle)
	assert.False(t, ok)
	assert.Equal(t, uint64(3), free.gpu[0])
}
