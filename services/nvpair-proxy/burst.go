// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"time"

	"nvpair-shared/usage"
)

// Use existing completed request counters only. Avoid storing a second
// history or reading the broker ledger on the inference path.
type burstKey struct {
	engine, model string
}
type burstSample struct {
	started int64
	seconds float64
	tokens  int64
}
type burstCost struct{ seconds, tokens float64 }

func (s *finishScheduler) watchBursts(ctx context.Context, path, owner string) {
	if owner == "" {
		return
	}
	go func() {
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for {
			costs := readBursts(path, owner, time.Now().UnixMilli(), s.benchmarkApps...)
			s.mu.Lock()
			s.bursts = costs
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	}()
}

func readBursts(path, owner string, now int64, benchmarkApps ...string) map[burstKey]burstCost {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var ledger struct {
		Owner     string
		Retention usage.Retention
		Rows      []usage.Cell
	}
	if json.NewDecoder(io.LimitReader(f, 32<<20)).Decode(&ledger) != nil || ledger.Owner != owner || !ledger.Retention.Days.Valid() {
		return nil
	}
	cutoff := max(now-usage.Day, ledger.Retention.Cut(0, now))
	groups := map[burstKey][]burstSample{}
	for _, r := range ledger.Rows {
		if slices.Contains(benchmarkApps, r.AppID) {
			continue
		}
		if r.Gateway != owner || r.Node != owner || r.Engine == "" || r.Model == "" ||
			r.Tier != 0 || r.At < cutoff || r.At > now || r.Completed != 1 || r.Attempts != 1 || r.DurationSamples != 1 || r.LatencySamples != 1 || r.OutputReported != 1 ||
			r.Output < 1 || r.Output > 1<<20 || r.LatencyMs < 0 || r.DurationMs <= r.LatencyMs || r.DurationMs > usage.Hour {
			continue
		}
		k := burstKey{r.Engine, r.Model}
		groups[k] = append(groups[k], burstSample{r.At - r.DurationMs, float64(r.DurationMs-r.LatencyMs) / 1000, r.Output})
	}
	costs := map[burstKey]burstCost{}
	for key, samples := range groups {
		if cost, ok := recentBurst(samples); ok {
			costs[key] = cost
		}
	}
	return costs
}

// Compare bursts with bursts, so a fast parent call or a long single
// generation doesn't set the price of a full batch. Subtract first-token
// latency above to avoid learning queue delay as execution time.
func recentBurst(rows []burstSample) (burstCost, bool) {
	slices.SortFunc(rows, func(a, b burstSample) int { return int(b.started - a.started) })
	for len(rows) >= 4 {
		n := 1
		for n < len(rows) && rows[0].started-rows[n].started <= 2000 {
			n++
		}
		if n >= 4 {
			times, tokens := make([]float64, n), make([]float64, n)
			for i, r := range rows[:n] {
				times[i] = r.seconds
				tokens[i] = float64(r.tokens)
			}
			slices.Sort(times)
			slices.Sort(tokens)
			return burstCost{(times[(n-1)/2] + times[n/2]) / 2, (tokens[(n-1)/2] + tokens[n/2]) / 2}, true
		}
		rows = rows[n:]
	}
	return burstCost{}, false
}
