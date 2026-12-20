// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"time"
)

// Called under scheduler.mu. Reserve only a warm, otherwise unused slot.
// Unlike primary dispatch, count even younger tickets ahead of a duplicate.
func (p *gatewayPlan) reserveSpare(options []finishOption, best, limit int, now time.Time) {
	s := &p.g.scheduler
	pending := 0
	for c := range s.claims {
		if c.waiting {
			pending++
		}
	}
	if pending >= s.raceLimit || options[best].live.Loaded != p.claim.model {
		return
	}
	finish := math.Inf(1)
	for i, o := range options {
		if o.candidate.id == p.claim.node || o.live.Loaded != o.profile.Model || limit >= o.profile.ContextTokens {
			continue
		}
		eta, busy := o.estimate(p.claim.tokens, s, now, math.MaxUint64, o.profile.prefill(p.prompt))
		if !busy && eta < finish {
			p.spare = &options[i]
			finish = eta
		}
	}
	if o := p.spare; o != nil {
		s.racing = true
		p.spareClaim = &finishClaim{node: o.candidate.id, engine: o.profile.Engine, model: o.profile.Model, started: now, tokens: p.claim.tokens, ticket: p.ticket, prefill: o.profile.prefill(p.prompt)}
		s.claims[p.spareClaim] = true
	}
}

func (p *gatewayPlan) endRaceLocked(second bool) {
	if p.spareClaim == nil {
		return
	}
	s := &p.g.scheduler
	if second {
		p.claim, p.spareClaim = p.spareClaim, p.claim
	}
	delete(s.claims, p.spareClaim)
	p.spare, p.spareClaim = nil, nil
	s.racing = false
}

func meaningful(data []byte) bool {
	var event struct {
		Choices []struct {
			Delta struct {
				Content, Reasoning string
				ReasoningContent   string `json:"reasoning_content"`
				Calls              []struct {
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
		}
	}
	if json.Unmarshal(data, &event) != nil {
		return false
	}
	for _, choice := range event.Choices {
		d := choice.Delta
		if strings.TrimSpace(d.Content) != "" || strings.TrimSpace(d.Reasoning) != "" || strings.TrimSpace(d.ReasoningContent) != "" {
			return true
		}
		for _, call := range d.Calls {
			if call.Function.Name != "" || call.Function.Arguments != "" {
				return true
			}
		}
	}
	return false
}

// Inspect complete SSE events, preserving the original prefix and buffered
// read-ahead for the winning stream. A role, heartbeat or empty delta cannot win.
func peekOutput(res *http.Response) bool {
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != 200 || kind != "text/event-stream" || res.Header.Get("Content-Encoding") != "" {
		return false
	}
	const maxPrefix = 256 << 10
	reader := bufio.NewReader(res.Body)
	var prefix, data bytes.Buffer
	defer func() { res.Body = &bodyWithPeek{io.MultiReader(&prefix, reader), res.Body} }()
	for prefix.Len() < maxPrefix {
		line, err := reader.ReadSlice('\n')
		prefix.Write(line)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return false
		}
		all := prefix.Bytes()
		line = bytes.TrimSpace(all[bytes.LastIndexByte(all[:len(all)-1], '\n')+1:])
		if len(line) == 0 {
			if meaningful(data.Bytes()) {
				return true
			}
			if bytes.Equal(bytes.TrimSpace(data.Bytes()), []byte("[DONE]")) {
				return false
			}
			data.Reset()
		} else if bytes.HasPrefix(line, []byte("data:")) {
			data.Write(bytes.TrimSpace(line[5:]))
			data.WriteByte('\n')
		}
	}
	return false
}

type raceResult struct {
	index int
	res   *http.Response
	err   error
	ready bool
}

func (r raceResult) close() {
	if r.res != nil {
		r.res.Body.Close()
	}
}

type raceTransport struct {
	primary, secondary http.RoundTripper
	target             candidate
	payload            []byte
	resolve            func(bool)
}

func (t raceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	other := req.Clone(req.Context())
	other.URL.Scheme, other.URL.Host, other.Host = t.target.url.Scheme, t.target.url.Host, t.target.url.Host
	other.Body = io.NopCloser(bytes.NewReader(t.payload))
	other.GetBody = nil
	other.ContentLength = int64(len(t.payload))
	other.Header.Del("Content-Length")
	results := make(chan raceResult)
	var cancel [2]context.CancelFunc
	winner := -1
	defer func() {
		for i, stop := range cancel {
			if i != winner {
				stop()
			}
		}
		t.resolve(winner == 1)
	}()
	for i, tr := range []http.RoundTripper{t.primary, t.secondary} {
		ctx, stop := context.WithCancel(req.Context())
		cancel[i] = stop
		r := []*http.Request{req, other}[i].WithContext(ctx)
		go func() {
			res, err := tr.RoundTrip(r)
			out := raceResult{i, res, err, err == nil && peekOutput(res)}
			select {
			case results <- out:
			case <-ctx.Done():
				out.close()
			}
		}()
	}
	timer := time.NewTimer(firstBodyTimeout)
	defer timer.Stop()
	var primary raceResult
	for range 2 {
		select {
		case <-req.Context().Done():
			primary.close()
			return nil, req.Context().Err()
		case <-timer.C:
			primary.close()
			return nil, errFirstBodyTimeout
		case out := <-results:
			if out.ready {
				winner = out.index
				primary.close()
				return out.res, nil
			}
			if out.index == 0 {
				primary = out
			} else {
				out.close()
			}
		}
	}
	if primary.res != nil {
		winner = 0
		return primary.res, nil
	}
	if primary.err == nil {
		primary.err = errors.New("no usable race response")
	}
	return nil, primary.err
}
