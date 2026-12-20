// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"sync"
	"time"

	"nvpair-shared/gateway"
)

const benchmarkPath = "/_pair/v1/benchmarks"

// Report saved results even after idle unload. Never wake an engine for a read.
func (s *finishScheduler) benchmarkProfiles() []routeProfile {
	out := []routeProfile{}
	for _, engine := range profiles {
		out = append(out, s.currentProfiles(engine.Name)...)
	}
	return out
}

func addBenchmarks(report *gateway.BenchmarkReport, node string, rows []routeProfile) {
	report.Sources = append(report.Sources, node)
	for _, p := range rows {
		if !p.valid(node, p.Engine) {
			continue
		}
		if _, ok := profileFor(p.Engine); !ok {
			continue
		}
		row := gateway.Benchmark{Node: node, Engine: p.Engine, Model: p.Model, At: p.BenchmarkedAt, Context: p.ContextTokens, Cold: p.Cold.TimeToFirstTokenSeconds.Median, Estimated: p.ColdEstimated, Warm: p.Warm.TimeToFirstTokenSeconds.Median, Prompt: p.PromptTokensPerSecond, Decode: p.Warm.DecodeTokensPerSecond.Median, RAM: p.Memory.RAM, VRAM: p.Memory.VRAM}
		if p.Full != nil {
			row.FullRate = p.Full.DecodeTokensPerSecond.Median
			row.FullSlots = p.FullSlots
		}
		report.Rows = append(report.Rows, row)
	}
}

// Only the local broker fans out. A peer's authenticated ingress always
// returns just that node's own snapshot, across all its engines.
func (p *Proxy) benchmarkReport() gateway.BenchmarkReport {
	report := gateway.BenchmarkReport{Rows: []gateway.Benchmark{}}
	addBenchmarks(&report, p.mesh.NodeUUID(), p.managed.scheduler.benchmarkProfiles())
	peers := map[string][]candidate{}
	for _, f := range p.enabledFacades() {
		for _, c := range f.resolveCandidates("") {
			if c.peerUUID != "" && c.url.Scheme == "https" && p.mesh.HasPin(c.peerUUID) {
				peers[c.peerUUID] = append(peers[c.peerUUID], c)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	for node, targets := range peers {
		wg.Go(func() {
			for _, c := range targets {
				u := *c.url
				u.Path = benchmarkPath
				var rows []routeProfile
				attempt, stop := context.WithTimeout(ctx, 650*time.Millisecond)
				err := capacityRead(attempt, p.candidateTransport(c), u.String(), &rows)
				stop()
				if err == nil && rows != nil && p.mesh.HasPin(node) {
					mu.Lock()
					addBenchmarks(&report, node, rows)
					mu.Unlock()
					return
				}
				if ctx.Err() != nil {
					return
				}
			}
		})
	}
	wg.Wait()
	return report
}
