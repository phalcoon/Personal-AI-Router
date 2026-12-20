// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nvpair-shared/usage"
)

func usageGroup(k usage.Key, group string) (string, string) {
	d := k.Dimensions
	switch group {
	case "application":
		return d.AppID, d.Application
	case "alias":
		return d.PublicID, d.Alias
	case "model":
		return d.Model, d.Model
	case "engine":
		return d.Engine, d.Engine
	case "gateway":
		return d.Gateway, d.Gateway
	case "node":
		return d.Node, d.Node
	case "period":
		layout := "2006-01-02"
		if k.Tier == 1 {
			layout += " 15:00"
		}
		key := time.UnixMilli(k.At).UTC().Format(layout)
		return key, key
	}
	return "", ""
}
func (l *usageLedger) report(q usage.Query, jobs []json.RawMessage, now int64) (usage.Report, error) {
	var result usage.Report
	groups := []string{"application", "alias", "model", "engine", "gateway", "node", "period"}
	if q.Tier < 0 || q.Tier > 2 || q.From < 0 || q.Until <= q.From || !slices.Contains(groups, q.Group) {
		return result, errors.New("invalid usage range or grouping")
	}
	for group := range q.Filter {
		if !slices.Contains(groups, group) {
			return result, errors.New("invalid usage filter")
		}
	}
	rows := map[string]usage.Row{}
	add := func(k usage.Key, s usage.Stats) {
		if k.At < q.From || k.At >= q.Until {
			return
		}
		for group, value := range q.Filter {
			if v, _ := usageGroup(k, group); v != value {
				return
			}
		}
		value, label := usageGroup(k, q.Group)
		if label == "" {
			label = "Unassigned"
		}
		row := rows[value]
		row.Value = value
		if row.Label == "" || row.Label > label {
			row.Label = label
		}
		row.Add(s)
		rows[value] = row
		result.Totals.Add(s)
	}
	l.mu.Lock()
	cut := l.file.Retention.Cut(q.Tier, now)
	result.Since = min(cut, now)
	if cut > now {
		result.Incomplete = true
	}
	for id, src := range l.file.Sources {
		result.Sources = append(result.Sources, id)
		if id != l.file.Owner && (src.More || now-src.Last > 30000) {
			result.Stale = append(result.Stale, id)
		}
		result.Since = max(result.Since, src.Since)
	}
	result.Incomplete = result.Incomplete || l.issue || q.From < result.Since || len(result.Stale) > 0
	for k, c := range l.rows {
		if k.Tier == q.Tier && k.At >= cut {
			add(k, c.Stats)
		}
	}
	l.mu.Unlock()
	slices.Sort(result.Sources)
	slices.Sort(result.Stale)
	for _, raw := range jobs {
		var j usageJob
		if json.Unmarshal(raw, &j) != nil || j.Detail == nil {
			continue
		}
		if j.State != "queued" && j.State != "running" {
			continue
		}
		j.each(func(dim usage.Dimensions, stats usage.Stats) {
			add(usage.Key{Dimensions: dim, Tier: q.Tier, At: j.Created}, stats)
		})
	}
	for _, r := range rows {
		result.Rows = append(result.Rows, r)
	}
	slices.SortFunc(result.Rows, func(a, b usage.Row) int {
		if q.Group == "period" {
			return cmp.Compare(b.Value, a.Value)
		}
		if n := cmp.Compare(b.DurationSamples+b.Active, a.DurationSamples+a.Active); n != 0 {
			return n
		}
		return cmp.Compare(a.Label, b.Label)
	})
	if len(result.Rows) > 1000 {
		result.Rows = result.Rows[:1000]
		result.Incomplete = true
	}
	return result, nil
}
