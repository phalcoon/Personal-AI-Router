// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/usage"
)

func TestBurstHistory_UsesOnlyRecentLocalGenerationTime(t *testing.T) {
	now := time.Now().UnixMilli()
	ledger := struct {
		Owner     string
		Retention usage.Retention
		Rows      []usage.Cell
	}{Owner: "node", Retention: usage.Retention{Days: usage.Default()}}
	for i, seconds := range []int64{5, 80, 100, 120, 150, 200, 300} {
		var r usage.Cell
		r.AppID = "app"
		r.PublicID = "alias"
		r.Model = "Qwen4-target"
		r.Engine = "basalt"
		r.Node, r.Gateway = "node", "node"
		r.LatencyMs = int64(i) * 20000
		r.DurationMs = seconds*1000 + r.LatencyMs
		r.At = now - 600000 + r.DurationMs + int64(i)*10
		r.Completed, r.Attempts, r.LatencySamples, r.DurationSamples, r.OutputReported = 1, 1, 1, 1, 1
		r.Output = seconds * 25
		ledger.Rows = append(ledger.Rows, r)
	}
	path := filepath.Join(t.TempDir(), "usage.json")
	write := func() {
		t.Helper()
		data, err := json.Marshal(ledger)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0600))
	}
	write()
	key := burstKey{"basalt", "Qwen4-target"}
	assert.Equal(t, map[burstKey]burstCost{key: {120, 3000}}, readBursts(path, "node", now))
	assert.Empty(t, readBursts(path, "node", now, "app"))
	assert.Equal(t, map[burstKey]burstCost{key: {120, 3000}}, readBursts(path, "node", now, "other"))
	assert.Empty(t, readBursts(path, "other", now))
	assert.Empty(t, readBursts(path, "node", now+usage.Day))
	ledger.Retention.Detail = 0
	write()
	assert.Empty(t, readBursts(path, "node", now))
}

func TestFinishScheduler_UsesMeasuredBurstCostForEveryEngine(t *testing.T) {
	for _, engine := range []string{"lmstudio", "ikllama", "basalt"} {
		t.Run(engine, func(t *testing.T) {
			opts := []finishOption{benchmarkOption(engine, 4, 13, .3, 110), benchmarkOption("peer", 1, 25, 1, 28)}
			opts[0].profile.RecentTokens = 3200
			opts[0].profile.RecentSeconds = 120
			g := &managedGateway{}
			for i, want := range []int{0, 0, 0, 0, 1, 0, 0, 0} {
				p := &gatewayPlan{g: g}
				t.Cleanup(p.release)
				require.Equal(t, want, p.choose(opts, 8192), "request %d", i+1)
			}
		})
	}
}

func TestFinishScheduler_RejectsSlowerFinishEvenAfterThirtySeconds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wait, cold float64
		want       int
	}{
		{"under threshold", 29, 25, 0}, {"long wait", 31, 25, 0}, {"cold start slower than queue", 31, 55, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &gatewayPlan{g: &managedGateway{}}
			opts := []finishOption{benchmarkOption("basalt", 4, 13, .3, 110), benchmarkOption("ikllama", 1, tc.cold, 1, 1)}
			opts[1].live.Loaded = ""
			s := &p.g.scheduler
			s.claims = map[*finishClaim]bool{}
			for range 4 {
				s.claims[&finishClaim{node: "basalt", engine: "basalt", model: opts[0].profile.Model, tokens: (tc.wait-.3)*110 + 1, started: time.Now()}] = true
			}
			assert.Equal(t, tc.want, p.choose(opts, 96))
			p.release()
		})
	}
}
