// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"nvpair-shared/gateway"
	"nvpair-shared/jobmetrics"
)

// One meter per logical inference. The disconnect watcher can take a snapshot
// while the upstream body is still being copied. Never share a mutable slice
// with the notification encoder.
type jobMeter struct {
	mu         sync.Mutex
	start      time.Time
	detail     jobmetrics.Detail
	lastOutput int64
}

func newJobMeter(r *http.Request, start time.Time, model string) *jobMeter {
	var nonce [16]byte
	rand.Read(nonce[:])
	m := &jobMeter{start: start}
	d := &m.detail
	d.RequestID = hex.EncodeToString(nonce[:])
	d.PublicID = model
	if app, ok := r.Context().Value(applicationKey{}).(gateway.Application); ok {
		d.ApplicationID, d.Application, d.KeyID = app.ID, app.Name, app.KeyID
		if peer, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
			d.ClientIP = peer.Addr().Unmap().String()
		}
		if policy, ok := r.Context().Value(catalogPolicyKey{}).(gateway.Policy); ok {
			for _, a := range policy.Aliases {
				if a.Name == model {
					d.PublicID = a.ID
					break
				}
			}
		}
	}
	return m
}

func (m *jobMeter) begin(engine, model, node string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &m.detail
	d.Attempts = append(d.Attempts, jobmetrics.Attempt{Number: len(d.Attempts) + 1, Engine: engine, Model: model, Node: node, StartedAt: time.Now().UnixMilli(), Outcome: "active"})
}
func (m *jobMeter) status(httpCode int, code string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a := &m.detail.Attempts[len(m.detail.Attempts)-1]
	if httpCode != 0 {
		a.HTTP = httpCode
	}
	if code != "" {
		a.Code = code
	}
}
func (m *jobMeter) snapshot(state string) *jobmetrics.Detail {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.detail
	d.Attempts = slices.Clone(d.Attempts)
	d.ElapsedMS = time.Since(m.start).Milliseconds()
	if len(d.Attempts) > 0 && state != "" {
		a := &d.Attempts[len(d.Attempts)-1]
		if a.Outcome == "active" {
			a.Outcome = state
			a.EndedAt = time.Now().UnixMilli()
			if state == "cancelled" {
				a.Code = "cancelled"
			} else if state == "failed" && a.Code == "" {
				a.Code = "interrupted"
			}
			if state == "retry" {
				m.detail.Attempts[len(d.Attempts)-1] = *a
			}
		}
	}
	if d.GenerationMS != nil && *d.GenerationMS > 0 && d.TokensPerSecond == nil && d.Output != nil {
		rate := float64(*d.Output) * 1000 / float64(*d.GenerationMS)
		d.TokensPerSecond = &rate
	}
	if d.GenerationMS == nil && d.FirstTokenMS != nil && m.lastOutput > *d.FirstTokenMS {
		elapsed := m.lastOutput - *d.FirstTokenMS
		d.GenerationMS = &elapsed
		if d.TokensPerSecond == nil && d.Output != nil && *d.Output > 1 {
			rate := float64(*d.Output-1) * 1000 / float64(elapsed)
			d.TokensPerSecond = &rate
		}
	}
	return &d
}

// Observe bytes as the proxy consumes them. No independent reader, unbounded
// buffer or request to change the client's stream options.
type usageReader struct {
	io.ReadCloser
	meter   *jobMeter
	parser  usageParser
	firstAt int64
	first   bool
}

func (m *jobMeter) observe(resp *http.Response) {
	if m == nil || resp.Body == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	kind := strings.ToLower(resp.Header.Get("Content-Type"))
	reader := &usageReader{ReadCloser: resp.Body, meter: m, firstAt: time.Since(m.start).Milliseconds()}
	reader.parser.stream = strings.HasPrefix(kind, "text/event-stream") || strings.Contains(kind, "ndjson")
	reader.parser.sse = strings.HasPrefix(kind, "text/event-stream")
	resp.Body = reader
}
func (b *usageReader) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	if n > 0 {
		m := b.meter
		elapsed := time.Since(m.start).Milliseconds()
		m.mu.Lock()
		if !b.first {
			first := b.firstAt
			m.detail.FirstByteMS = &first
			b.first = true
		}
		b.parser.feed(buf[:n], m, elapsed)
		m.mu.Unlock()
	}
	return n, err
}
