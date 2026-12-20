// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package usage defines the bounded, metadata-only usage exchange.
package usage

import "time"

const Day = int64(24 * time.Hour / time.Millisecond)
const Hour = Day / 24

// -1 is indefinite, 0 is disabled, and positive values are days.
type Days struct {
	Detail int `json:"detail"`
	Hourly int `json:"hourly"`
	Daily  int `json:"daily"`
}

func Default() Days { return Days{90, 365, -1} }
func (d Days) Valid() bool {
	for _, n := range []int{d.Detail, d.Hourly, d.Daily} {
		if n < -1 || n > 36500 {
			return false
		}
	}
	return true
}

type Retention struct {
	Days
	// Durable lower bounds survive a policy extension and a missed disable.
	Floors [3]int64 `json:"floors"`
	Reset  [3]int64 `json:"reset"`
}

func (r Retention) Cut(tier int, now int64) int64 {
	days := [3]int{r.Detail, r.Hourly, r.Daily}[tier]
	if days == 0 {
		return 1<<53 - 1
	}
	bound := r.Floors[tier]
	if days > 0 {
		bound = max(bound, now-int64(days)*Day)
	}
	if tier == 1 {
		return bound / Hour * Hour
	}
	if tier == 2 {
		return bound / Day * Day
	}
	return bound
}
func (r Retention) Change(d Days, now int64) Retention {
	next := r
	next.Days = d
	for i, old := range []int{r.Detail, r.Hourly, r.Daily} {
		n := []int{d.Detail, d.Hourly, d.Daily}[i]
		if n == old {
			continue
		}
		if n == 0 || old == 0 {
			next.Reset[i] = now
			next.Floors[i] = max(r.Floors[i], now)
			continue
		}
		next.Floors[i] = max(r.Floors[i], r.Cut(i, now), next.Cut(i, now))
	}
	return next
}

type Dimensions struct {
	Application string `json:"application"`
	Alias       string `json:"alias"`
	Model       string `json:"model"`
	Engine      string `json:"engine"`
	Gateway     string `json:"gateway"`
	Node        string `json:"node"`
	AppID       string `json:"appId,omitempty"`
	PublicID    string `json:"publicId,omitempty"`
}
type Stats struct {
	Active            int64   `json:"active,omitempty"`
	Completed         int64   `json:"completed,omitempty"`
	Failed            int64   `json:"failed,omitempty"`
	Cancelled         int64   `json:"cancelled,omitempty"`
	Attempts          int64   `json:"attempts,omitempty"`
	FailedAttempts    int64   `json:"failedAttempts,omitempty"`
	AttemptMs         int64   `json:"attemptMs,omitempty"`
	Input             int64   `json:"input,omitempty"`
	Output            int64   `json:"output,omitempty"`
	Reasoning         int64   `json:"reasoning,omitempty"`
	Tokens            int64   `json:"tokens,omitempty"`
	Reported          int64   `json:"reported,omitempty"`
	InputReported     int64   `json:"inputReported,omitempty"`
	OutputReported    int64   `json:"outputReported,omitempty"`
	ReasoningReported int64   `json:"reasoningReported,omitempty"`
	LatencyMs         int64   `json:"latencyMs,omitempty"`
	LatencySamples    int64   `json:"latencySamples,omitempty"`
	DurationMs        int64   `json:"durationMs,omitempty"`
	DurationSamples   int64   `json:"durationSamples,omitempty"`
	RateSamples       int64   `json:"rateSamples,omitempty"`
	RateSum           float64 `json:"rateSum,omitempty"`
}

func (s *Stats) Add(v Stats) {
	s.Active += v.Active
	s.Completed += v.Completed
	s.Failed += v.Failed
	s.Cancelled += v.Cancelled
	s.Attempts += v.Attempts
	s.FailedAttempts += v.FailedAttempts
	s.AttemptMs += v.AttemptMs
	s.Input += v.Input
	s.Output += v.Output
	s.Reasoning += v.Reasoning
	s.Tokens += v.Tokens
	s.Reported += v.Reported
	s.InputReported += v.InputReported
	s.OutputReported += v.OutputReported
	s.ReasoningReported += v.ReasoningReported
	s.LatencyMs += v.LatencyMs
	s.LatencySamples += v.LatencySamples
	s.DurationMs += v.DurationMs
	s.DurationSamples += v.DurationSamples
	s.RateSamples += v.RateSamples
	s.RateSum += v.RateSum
}

type Key struct {
	Dimensions
	Tier int   `json:"tier"`
	At   int64 `json:"at"`
}
type Cell struct {
	Key
	Stats
	Seq uint64 `json:"seq"`
}
type Cursor struct {
	Generation string `json:"generation"`
	Seq        uint64 `json:"seq"`
}
type Page struct {
	Cursor
	More  bool   `json:"more"`
	Since int64  `json:"since"`
	Cells []Cell `json:"cells,omitempty"`
}
type Query struct {
	From   int64             `json:"from"`
	Until  int64             `json:"until"`
	Tier   int               `json:"tier"`
	Group  string            `json:"group"`
	Filter map[string]string `json:"filter,omitempty"`
}
type Row struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Stats
}
type Report struct {
	Sources    []string `json:"sources"`
	Rows       []Row    `json:"rows"`
	Totals     Stats    `json:"totals"`
	Stale      []string `json:"stale"`
	Incomplete bool     `json:"incomplete"`
	Since      int64    `json:"since"`
}
type Preview struct {
	Detail int `json:"detail"`
	Hourly int `json:"hourly"`
	Daily  int `json:"daily"`
}
