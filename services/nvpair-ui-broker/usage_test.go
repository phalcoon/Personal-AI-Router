// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nvpair-shared/jobmetrics"
	"nvpair-shared/usage"
	"nvpair-ui-broker/workloadstore"
)

func usageFixture(t *testing.T, owner string, i int, at int64) json.RawMessage {
	t.Helper()
	zero := int64(0)
	total := int64(17)
	rate := 12.5
	raw, err := json.Marshal(usageJob{Origin: owner, State: "completed", Model: "public", Created: at - 100, Completed: at,
		Detail: &jobmetrics.Detail{RequestID: fmt.Sprintf("%032x", i), Application: "Fixture", ApplicationID: strings.Repeat("a", 32), KeyID: strings.Repeat("b", 32), PublicID: "alias", ClientIP: "192.0.2.1", ElapsedMS: 100, FirstTokenMS: &zero, Output: &zero, Total: &total, TokensPerSecond: &rate,
			Attempts: []jobmetrics.Attempt{
				{Number: 1, Engine: "basalt", Node: "first", Model: "native", StartedAt: at - 100, EndedAt: at - 90, Outcome: "retry"},
				{Number: 2, Engine: "ollama", Node: "second", Model: fmt.Sprint(i), StartedAt: at - 90, EndedAt: at, Outcome: "completed"},
			}}})
	require.NoError(t, err)
	return raw
}

func TestUsageReplayAndPrivacy(t *testing.T) {
	now := int64(1700000000000)
	path := filepath.Join(t.TempDir(), "usage.json")
	l := openUsage(path, "origin", now)
	raw := usageFixture(t, "origin", 1, now)
	require.True(t, l.record(raw, now))
	require.False(t, l.record(usageFixture(t, "peer", 1, now), now))
	require.NoError(t, l.flush())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(data), "192.0.2.1")
	require.NotContains(t, string(data), strings.Repeat("b", 32))
	l = openUsage(path, "origin", now)
	require.False(t, l.record(raw, now))
	q := usage.Query{From: now - usage.Day, Until: now + 1, Group: "engine", Tier: 2}
	report, err := l.report(q, nil, now)
	require.NoError(t, err)
	require.Len(t, report.Rows, 2)
	require.Equal(t, "ollama", report.Rows[0].Label)
	require.EqualValues(t, 1, report.Rows[1].FailedAttempts)
	require.EqualValues(t, 1, report.Totals.Completed)
	require.EqualValues(t, 2, report.Totals.Attempts)
	require.EqualValues(t, 1, report.Totals.OutputReported)
	require.Zero(t, report.Totals.InputReported)
	require.EqualValues(t, 17, report.Totals.Tokens)
	require.EqualValues(t, 100, report.Totals.AttemptMs)
	q.Filter = map[string]string{"model": "native"}
	report, err = l.report(q, nil, now)
	require.NoError(t, err)
	require.Zero(t, report.Totals.Completed)
	require.EqualValues(t, 1, report.Totals.FailedAttempts)
}

func TestUsageBackfill(t *testing.T) {
	now := int64(1700000000000)
	a, b := openUsage("", "a", now), openUsage("", "b", now)
	for i := range 150 {
		require.True(t, a.record(usageFixture(t, "a", i, now), now))
	}
	start := b.cursor("a")
	first := a.page(start, now)
	require.True(t, first.More)
	require.NoError(t, b.merge("a", start, first, now))
	q := usage.Query{From: now - usage.Day, Until: now + 1, Group: "application", Tier: 2}
	partial, err := b.report(q, nil, now)
	require.NoError(t, err)
	require.Contains(t, partial.Stale, "a")
	require.True(t, a.record(usageFixture(t, "a", 151, now), now))
	for range 5 {
		after := b.cursor("a")
		page := a.page(after, now)
		require.NoError(t, b.merge("a", after, page, now))
		if !page.More {
			break
		}
	}
	require.NoError(t, b.merge("a", start, first, now))
	full, err := b.report(q, nil, now)
	require.NoError(t, err)
	require.Empty(t, full.Stale)
	require.EqualValues(t, 151, full.Totals.Completed)
	require.EqualValues(t, 302, full.Totals.Attempts)
	q.Tier = 0
	detail, err := b.report(q, nil, now)
	require.NoError(t, err)
	require.Equal(t, full.Totals, detail.Totals)
	stale, err := b.report(q, nil, now+31000)
	require.NoError(t, err)
	require.Contains(t, stale.Stale, "a")
	r := a.file.Retention.Change(usage.Days{Detail: 1, Hourly: 1, Daily: -1}, now)
	later := now + 2*usage.Day
	a.prune(r, later, false)
	b.prune(r, later, false)
	c := openUsage("", "c", later)
	c.prune(r, later, false)
	for range 5 {
		cursor := c.cursor("a")
		page := a.page(cursor, later)
		require.NoError(t, c.merge("a", cursor, page, later))
		if !page.More {
			break
		}
	}
	for _, tier := range []int{0, 1, 2} {
		q.Tier = tier
		report, err := c.report(q, nil, later)
		require.NoError(t, err)
		if tier != 2 {
			require.Zero(t, report.Totals.Completed)
		} else {
			require.EqualValues(t, 151, report.Totals.Completed)
		}
	}
}

func TestUsageIngressWithDetailOff(t *testing.T) {
	now := usageNow()
	b := &Broker{nodeID: "origin", workloads: workloadstore.New(), usage: openUsage("", "origin", now)}
	b.applyRetention(usage.Retention{Days: usage.Days{Daily: -1}})
	q := usage.Query{From: now - usage.Day, Until: now + 1, Group: "gateway", Tier: 2}
	event := func(i int, state string) json.RawMessage {
		t.Helper()
		var info map[string]any
		require.NoError(t, json.Unmarshal(usageFixture(t, "", i, now), &info))
		info["id"] = fmt.Sprint(i)
		info["state"] = state
		info["engine"] = "basalt"
		if state == "running" {
			delete(info, "completedAt")
		}
		raw, err := json.Marshal(map[string]any{"workloadInfo": info})
		require.NoError(t, err)
		return raw
	}
	for i, state := range []string{"failed", "cancelled", "completed"} {
		b.routeProxyWorkload("workload:started", event(i, "running"))
		report, err := b.usage.report(q, b.workloads.ActiveSnapshot(), now)
		require.NoError(t, err)
		require.EqualValues(t, 1, report.Totals.Active)
		b.routeProxyWorkload("workload:completed", event(i, state))
		b.routeProxyWorkload("workload:completed", event(i, state))
		require.Zero(t, b.workloads.Len())
	}
	report, err := b.usage.report(q, nil, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, report.Totals.Completed)
	require.EqualValues(t, 1, report.Totals.Cancelled)
	require.EqualValues(t, 1, report.Totals.Failed)
}

func TestUsageDisabledRestart(t *testing.T) {
	now := int64(1700000000000)
	path := filepath.Join(t.TempDir(), "usage.json")
	l := openUsage(path, "a", now)
	r := l.file.Retention.Change(usage.Days{Daily: -1}, now)
	l.prune(r, now, false)
	raw := usageFixture(t, "a", 1, now)
	require.True(t, l.record(raw, now))
	require.NoError(t, l.flush())
	l = openUsage(path, "a", now)
	require.Empty(t, l.file.Seen)
	require.False(t, l.record(raw, now))
	require.Len(t, l.rows, 2)
	off := r.Change(usage.Days{}, now+1)
	require.Equal(t, 2, l.prune(off, now+1, true).Daily)
	require.Len(t, l.rows, 2)
	l.prune(off.Change(usage.Default(), now+2), now+2, false)
	require.NoError(t, l.flush())
	require.Empty(t, openUsage(path, "a", now+3).rows)
}
