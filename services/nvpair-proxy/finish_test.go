// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/clustertrust"
	"nvpair-shared/gateway"
)

func benchmarkOption(engine string, slots int, cold, warm, rate float64) finishOption {
	model := "Qwen4-" + engine
	profile := routeProfile{Engine: engine, Model: model, Variant: "standard", ContextTokens: 131072, Cold: timingSample{2, medianValue{cold}, medianValue{rate}}, Warm: timingSample{4, medianValue{warm}, medianValue{rate}}}
	return finishOption{profile: profile, candidate: candidate{id: engine, gatewayModel: model}, live: servingCapacity{Loaded: model, Slots: slots}}
}
func TestFinishScheduler_AccountsForWarmthQueueAndReservedCapacity(t *testing.T) {
	p := &gatewayPlan{g: &managedGateway{}}
	options := []finishOption{benchmarkOption("basalt", 4, 13.14, .296, 110.34), benchmarkOption("ikllama", 1, 57, 1.18, 14.28)}
	check := func(want int) {
		t.Helper()
		require.Equal(t, want, p.choose(options, 0))
		p.release()
		assert.Empty(t, p.g.scheduler.claims)
	}
	options[0].live.Outstanding = 27
	check(0)
	options[0].live.Outstanding = 28
	check(1)
	options[1].live.Loaded = ""
	check(0)
	options[0].live.Loaded = ""
	options[0].live.Outstanding = 0
	options[1].live.Loaded = options[1].profile.Model
	check(1)
	options[0].live.Loaded = options[0].profile.Model
	options[0].live.Outstanding = 28
	options[1].live.Outstanding = 1
	check(0)
	options[1].live.Outstanding = 0
	other := &gatewayPlan{g: p.g}
	require.Equal(t, 1, other.choose(options, 0))
	require.Equal(t, 0, p.choose(options, 0))
	other.release()
	p.release()
	options[1].profile.Variant = "uncensored"
	check(-1)
	options[1].profile = routeProfile{}
	check(-1)
}
func TestFinishScheduler_UsesFullBatchTimingOnlyAtMeasuredCapacity(t *testing.T) {
	p := &gatewayPlan{g: &managedGateway{}}
	options := []finishOption{benchmarkOption("basalt", 4, 13, .3, 110), benchmarkOption("ikllama", 1, 57, 1.18, 14.28)}
	options[0].profile.FullSlots = 4
	options[0].profile.Full = &timingSample{12, medianValue{.8}, medianValue{59}}
	for _, tc := range []struct{ jobs, slots, want int }{{11, 4, 0}, {12, 4, 1}, {12, 8, 0}} {
		options[0].live.Outstanding = tc.jobs
		options[0].live.Slots = tc.slots
		assert.Equal(t, tc.want, p.choose(options, 0))
		p.release()
	}
	p.models = map[string][]string{"basalt": {"Qwen4-basalt"}, "ikllama": {"Qwen4-ikllama"}}
	options[0].profile.RecentTokens = 1024
	options[0].live.Slots = 4
	// A queued completion beats a free slot with slow decoding.
	assert.Equal(t, 0, p.choose(options, 0))
	p.release()
	options[0].live.Outstanding = 8
	assert.Equal(t, 0, p.choose(options, 0))
	p.release()
}

func TestFinishScheduler_UsesPinnedLiveCapacityAndRechecksOnRetry(t *testing.T) {
	callerDir, servingDir := pairedModelDirs(t)
	var free atomic.Bool
	makeNode := func(engine, dir string, active bool) (*facade, routeProfile) {
		t.Helper()
		prof, ok := profileFor(engine)
		require.True(t, ok)
		f := testProxy(prof, NewDiscovery(), prof.FacadePort).soleFacade()
		f.host.mesh = clustertrust.Open(dir)
		t.Cleanup(f.host.closeIdleTransports)
		option := benchmarkOption(engine, 1, 58, 1.2, 14)
		if active {
			option = benchmarkOption(engine, 4, 13, .3, 110)
		}
		b := option.profile
		b.NodeUUID = f.host.mesh.NodeUUID()
		f.host.managed.scheduler.profiles = []routeProfile{b}
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/metrics":
				if free.Load() {
					assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"engine": map[string]string{"model": b.Model}, "live": map[string]any{"state": "idle", "slots": map[string]int{"total": 4}}}))
					return
				}
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"engine": map[string]string{"model": b.Model}, "live": map[string]any{"state": "generating", "queued": 64, "slots": map[string]int{"active": 4, "total": 4}}}))
			case "/health":
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]int{"slots_idle": 1}))
			case "/v1/models":
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": b.Model}}}))
			default:
				t.Errorf("unexpected probe %s", r.URL.Path)
			}
		}))
		t.Cleanup(backend.Close)
		node := nodeForModel(t, engine, backend.URL, b.Model)
		require.NoError(t, f.setLocalBackend(localBackend{Host: "127.0.0.1", Port: node.Port, Healthy: true}))
		f.discovery.SetLocal(node)
		return f, b
	}
	first, a := makeNode("basalt", callerDir, true)
	second, b := makeNode("ikllama", servingDir, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(second.handleClusterIngress))
	server.TLS = second.host.mesh.ServerTLSConfig()
	server.StartTLS()
	t.Cleanup(server.Close)
	proxy := first.host
	remote := newFacade(proxy, second.profile, NewDiscovery(), second.profile.FacadePort)
	node := nodeForModel(t, "ikllama", server.URL, b.Model)
	node.ClusterUUID = b.NodeUUID
	remote.discovery.SetSubscribed([]Node{node})
	proxy.facades["ikllama"] = remote
	g := &proxy.managed
	g.init(t.Context(), proxy, t.TempDir())
	report := proxy.benchmarkReport()
	require.ElementsMatch(t, []string{a.NodeUUID, b.NodeUUID}, report.Sources)
	require.Len(t, report.Rows, 2)
	assert.Equal(t, b.Model, report.Rows[1].Model)
	assert.Zero(t, report.Rows[1].At)
	addBenchmarks(&report, a.NodeUUID, []routeProfile{b})
	assert.Len(t, report.Rows, 2, "a peer cannot claim measurements for a different node")
	policy := gateway.New("primary")
	app := gateway.Application{KeyID: "sample", State: "enabled"}
	policy.Apps = []gateway.Application{app}
	g.current = gateway.Update{Policy: policy, Listener: gateway.Listener{Enabled: true}}
	g.deadline = time.Now().Add(time.Minute)
	plan := newGatewayPlan(g, policy, app, "group", []gateway.Member{{Engine: a.Engine, Model: a.Model}, {Engine: b.Engine, Model: b.Model}})
	plan.body = []byte(`{"model":"group"}`)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(plan.body)))
	chosen, owners := plan.next(r)
	require.Same(t, remote, chosen)
	require.Len(t, owners, 1)
	assert.Equal(t, b.Model, owners[0].gatewayModel)
	plan.tried[gatewayAttempt{b.Engine, node.ID, b.Model}] = true
	chosen, _ = plan.next(r)
	assert.Same(t, first, chosen)
	require.NotNil(t, plan.claim)
	assert.True(t, plan.claim.waiting)
	plan.release()
	assert.Empty(t, g.scheduler.claims)

	// Both engines full. The oldest waiting job can move to a newly
	// available local slot without consuming a dispatch or retry.
	delete(plan.tried, gatewayAttempt{b.Engine, node.ID, b.Model})
	busy := &gatewayPlan{g: g, body: plan.body}
	defer busy.release()
	require.Equal(t, 0, busy.choose([]finishOption{{profile: b, candidate: candidate{id: node.ID}, live: servingCapacity{Loaded: b.Model, Slots: 1}}}, 0))
	chosen, _ = plan.next(r)
	require.Same(t, remote, chosen)
	require.NotNil(t, plan.claim)
	require.True(t, plan.claim.waiting)
	before := plan.ticket
	free.Store(true)
	require.True(t, plan.awaitSlot(r, time.Now().Add(3*time.Second), time.Millisecond, func(f *facade, c candidate) {
		chosen = f
		assert.Equal(t, a.Model, c.gatewayModel)
	}))
	assert.Same(t, first, chosen)
	assert.False(t, plan.claim.waiting)
	assert.Equal(t, before, plan.ticket)
	assert.Empty(t, plan.tried)
	plan.release()
	busy.release()
	assert.Empty(t, g.scheduler.claims)
}

func TestFinishScheduler_PricesDecodedPromptAndTools(t *testing.T) {
	opts := []finishOption{benchmarkOption("one", 1, 20, .2, 100), benchmarkOption("two", 1, 20, 1, 70)}
	opts[0].profile.PromptTokensPerSecond = 500
	opts[1].profile.PromptTokensPerSecond = 5000
	opts[0].profile.PromptTokens.Median = 64
	assert.Zero(t, opts[0].profile.prefill(60))
	p := &gatewayPlan{g: &managedGateway{}}
	require.Equal(t, 0, p.choose(opts, 64))
	p.release()
	p.body = []byte(`{"messages":[{"content":"` + strings.Repeat(`\u0061`, 4000) + `"}],"tools":[{"description":"` + strings.Repeat("word", 1000) + `"}],"max_tokens":64}`)
	limit, ok := p.outputLimit()
	require.True(t, ok)
	assert.InDelta(t, 2000, p.prompt, 20)
	assert.Equal(t, 1, p.choose(opts, limit))
	p.release()
}

func TestFinishScheduler_WaitersKeepOrderAndCancelWithoutDispatch(t *testing.T) {
	g := &managedGateway{}
	opts := []finishOption{benchmarkOption("one", 1, 20, .2, 100)}
	a, b, c := &gatewayPlan{g: g}, &gatewayPlan{g: g}, &gatewayPlan{g: g}
	for _, p := range []*gatewayPlan{a, b, c} {
		require.Equal(t, 0, p.choose(opts, 64))
		t.Cleanup(p.release)
	}
	require.False(t, a.claim.waiting)
	require.True(t, b.claim.waiting)
	a.release()
	require.Equal(t, 0, c.choose(opts, 64))
	require.True(t, c.claim.waiting)
	require.Equal(t, 0, b.choose(opts, 64))
	require.False(t, b.claim.waiting)
	assert.Len(t, g.scheduler.claims, 2)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	assert.False(t, c.awaitSlot(r.WithContext(ctx), time.Now().Add(time.Minute), time.Second, func(*facade, candidate) { t.Fatal("dispatched cancelled request") }))
}
