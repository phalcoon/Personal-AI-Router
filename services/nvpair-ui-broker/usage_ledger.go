// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"nvpair-shared/gateway"
	"nvpair-shared/jobmetrics"
	"nvpair-shared/usage"
)

// Only the ingress broker increments cells. Peers replace a versioned cell
// with its absolute value, so duplicate pages never add work a second time.
type usageSource struct {
	usage.Cursor
	Last  int64
	Since int64
	More  bool
}
type ledgerFile struct {
	Owner     string
	Retention usage.Retention
	Sources   map[string]usageSource
	Seen      map[string]int64
	Through   int64
	Rows      []usage.Cell
}
type usageLedger struct {
	mu    sync.Mutex
	path  string
	file  ledgerFile
	rows  map[usage.Key]usage.Cell
	dirty bool
	issue bool
	// Sorted local index, reused across a multi-page backfill.
	index []usage.Key
}

type usageJob struct {
	Origin    string             `json:"originatedFrom"`
	State     string             `json:"state"`
	Model     string             `json:"model"`
	Engine    string             `json:"engine"`
	Node      string             `json:"scheduledOn"`
	Created   int64              `json:"createdAt"`
	Completed int64              `json:"completedAt"`
	Detail    *jobmetrics.Detail `json:"detail"`
}

func openUsage(path, owner string, now int64) *usageLedger {
	l := &usageLedger{path: path, rows: make(map[usage.Key]usage.Cell)}
	data, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(data, &l.file) == nil && l.file.Owner == owner && l.file.Sources[owner].Generation != "" && l.file.Seen != nil {
		for _, c := range l.file.Rows {
			if c.Tier < 0 || c.Tier > 2 || c.Gateway == "" || c.Seq == 0 {
				l.issue = true
				continue
			}
			l.rows[c.Key] = c
		}
		l.file.Rows = nil
		return l
	}
	if path != "" && !os.IsNotExist(err) {
		l.issue = true
	}
	var generation [16]byte
	rand.Read(generation[:])
	l.file = ledgerFile{Owner: owner, Retention: usage.Retention{Days: usage.Default()}, Sources: map[string]usageSource{owner: {Cursor: usage.Cursor{Generation: hex.EncodeToString(generation[:])}, Since: now}}, Seen: map[string]int64{}}
	l.dirty = true
	return l
}
func (l *usageLedger) flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.dirty || l.path == "" {
		return nil
	}
	f := l.file
	if f.Retention.Detail == 0 {
		f.Seen = map[string]int64{}
		for _, at := range l.file.Seen {
			f.Through = max(f.Through, at)
		}
	}
	for _, cell := range l.rows {
		f.Rows = append(f.Rows, cell)
	}
	if err := gateway.Save(l.path, f); err != nil {
		l.issue = true
		return err
	}
	l.dirty = false
	return nil
}

func (j usageJob) each(fn func(usage.Dimensions, usage.Stats)) {
	d := j.Detail
	if d == nil {
		return
	}
	dim := usage.Dimensions{Gateway: j.Origin, Alias: j.Model, PublicID: d.PublicID, Application: d.Application, AppID: d.ApplicationID, Engine: j.Engine, Node: j.Node, Model: j.Model}
	if dim.Application == "" {
		dim.Application = "Local PAIR"
		dim.AppID = "local"
	}
	if len(d.Attempts) > 0 {
		a := d.Attempts[len(d.Attempts)-1]
		dim.Engine, dim.Node, dim.Model = a.Engine, a.Node, a.Model
	}
	var s usage.Stats
	switch j.State {
	case "running", "queued":
		s.Active = 1
		fn(dim, s)
		return
	case "completed":
		s.Completed = 1
	case "failed":
		s.Failed = 1
	case "cancelled":
		s.Cancelled = 1
	default:
		return
	}
	for _, a := range d.Attempts {
		target := dim
		target.Engine, target.Model, target.Node = a.Engine, a.Model, a.Node
		attempt := usage.Stats{Attempts: 1, AttemptMs: max(0, a.EndedAt-a.StartedAt)}
		if a.Outcome == "retry" || a.Outcome == "failed" {
			attempt.FailedAttempts = 1
		}
		fn(target, attempt)
	}
	s.DurationMs = d.ElapsedMS
	s.DurationSamples = 1
	if d.FirstTokenMS != nil {
		s.LatencyMs = *d.FirstTokenMS
		s.LatencySamples = 1
	}
	if d.TokensPerSecond != nil {
		s.RateSum = *d.TokensPerSecond
		s.RateSamples = 1
	}
	if d.Input != nil {
		s.Input = *d.Input
		s.InputReported = 1
	}
	if d.Output != nil {
		s.Output = *d.Output
		s.OutputReported = 1
	}
	if d.Reasoning != nil {
		s.Reasoning = *d.Reasoning
		s.ReasoningReported = 1
	}
	if d.Total != nil {
		s.Tokens = *d.Total
		s.Reported = 1
	}
	fn(dim, s)
}
func (l *usageLedger) record(raw json.RawMessage, now int64) bool {
	var j usageJob
	if json.Unmarshal(raw, &j) != nil || j.Detail.Clean() == nil || j.Completed <= 0 || j.Completed > now+usage.Hour || (j.State != "completed" && j.State != "failed" && j.State != "cancelled") {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f := &l.file
	if j.Origin != f.Owner {
		return false
	}
	digest := sha256.Sum256([]byte(j.Origin + "\x00" + j.Detail.RequestID))
	key := hex.EncodeToString(digest[:])
	if _, ok := f.Seen[key]; ok {
		return false
	}
	if j.Completed <= f.Through {
		return false
	}
	f.Seen[key] = j.Completed
	source := f.Sources[f.Owner]
	j.each(func(dim usage.Dimensions, stats usage.Stats) {
		// Millisecond cells let a disconnected peer backfill detail metrics
		// without exchanging connection addresses or full Jobs snapshots.
		for i, width := range []int64{1, usage.Hour, usage.Day} {
			k := usage.Key{Dimensions: dim, Tier: i, At: j.Completed / width * width}
			if k.At < f.Retention.Cut(k.Tier, now) || j.Completed < f.Retention.Reset[k.Tier] {
				continue
			}
			c := l.rows[k]
			c.Key = k
			c.Stats.Add(stats)
			source.Seq++
			c.Seq = source.Seq
			l.rows[k] = c
		}
	})
	f.Sources[f.Owner] = source
	l.index = nil
	l.dirty = true
	return true
}

func (l *usageLedger) prune(r usage.Retention, now int64, preview bool) usage.Preview {
	l.mu.Lock()
	defer l.mu.Unlock()
	var counts usage.Preview
	for k := range l.rows {
		if r.Reset[k.Tier] != l.file.Retention.Reset[k.Tier] || k.At < r.Cut(k.Tier, now) {
			if k.Tier == 0 {
				counts.Detail += int(l.rows[k].DurationSamples)
			} else if k.Tier == 1 {
				counts.Hourly++
			} else {
				counts.Daily++
			}
			if !preview {
				delete(l.rows, k)
				if k.Gateway == l.file.Owner {
					l.index = nil
				}
				l.dirty = true
			}
		}
	}
	if !preview {
		cut := r.Cut(0, now)
		if r.Detail == 0 {
			cut = now - 300000
		}
		for id, at := range l.file.Seen {
			if at < cut {
				l.file.Through = max(l.file.Through, at)
				delete(l.file.Seen, id)
				l.dirty = true
			}
		}
		if l.file.Retention != r {
			l.dirty = true
			l.file.Retention = r
		}
	}
	return counts
}

func (l *usageLedger) page(after usage.Cursor, now int64) usage.Page {
	l.mu.Lock()
	defer l.mu.Unlock()
	src := l.file.Sources[l.file.Owner]
	out := usage.Page{Cursor: src.Cursor, Since: src.Since}
	if after.Generation != src.Generation {
		after.Seq = 0
	}
	if after.Seq >= src.Seq {
		return out
	}
	if l.index == nil {
		for k := range l.rows {
			if k.Gateway == l.file.Owner {
				l.index = append(l.index, k)
			}
		}
		slices.SortFunc(l.index, func(a, b usage.Key) int { return cmp.Compare(l.rows[a].Seq, l.rows[b].Seq) })
	}
	start, _ := slices.BinarySearchFunc(l.index, after.Seq+1, func(k usage.Key, seq uint64) int { return cmp.Compare(l.rows[k].Seq, seq) })
	for _, k := range l.index[start:] {
		if k.At < l.file.Retention.Cut(k.Tier, now) {
			continue
		}
		if len(out.Cells) == 128 {
			out.More = true
			out.Seq = out.Cells[127].Seq
			break
		}
		out.Cells = append(out.Cells, l.rows[k])
	}
	return out
}
func (l *usageLedger) cursor(peer string) usage.Cursor {
	l.mu.Lock()
	defer l.mu.Unlock()
	src, ok := l.file.Sources[peer]
	if !ok {
		l.file.Sources[peer] = usageSource{More: true}
		l.dirty = true
	}
	return src.Cursor
}
func (l *usageLedger) merge(peer string, requested usage.Cursor, page usage.Page, now int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	src := l.file.Sources[peer]
	if src.Cursor != requested {
		return nil
	}
	if peer == l.file.Owner || page.Generation == "" || len(page.Cells) > 128 {
		return errors.New("invalid usage source")
	}
	if page.Generation == src.Generation && page.Seq < src.Seq {
		return errors.New("usage sequence rollback")
	}
	for _, c := range page.Cells {
		if c.Gateway != peer || c.Seq == 0 || c.Seq > page.Seq || c.Tier < 0 || c.Tier > 2 || c.At < 0 || c.At > now+usage.Hour || c.Tier == 1 && c.At%usage.Hour != 0 || c.Tier == 2 && c.At%usage.Day != 0 {
			return errors.New("invalid usage cell")
		}
	}
	if page.Generation != src.Generation {
		for k := range l.rows {
			if k.Gateway == peer {
				delete(l.rows, k)
			}
		}
	}
	for _, c := range page.Cells {
		if c.At >= l.file.Retention.Cut(c.Tier, now) && c.Seq > l.rows[c.Key].Seq {
			l.rows[c.Key] = c
		}
	}
	l.file.Sources[peer] = usageSource{Cursor: page.Cursor, Last: now, More: page.More, Since: page.Since}
	l.dirty = l.dirty || src.Cursor != page.Cursor || src.More != page.More
	return nil
}

func usageNow() int64 { return time.Now().UnixMilli() }
