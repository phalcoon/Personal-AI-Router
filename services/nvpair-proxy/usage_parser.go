// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"strconv"
)

// This is a passive observer, never a request validator. It tracks only
// protocol object paths and short numeric literals. String values are skipped
// byte by byte, even when a tool call or generated string spans many reads.
type usageParser struct {
	stream, sse                        bool
	prefix                             int
	stack                              [32]usageLevel
	depth                              int
	quoted, key, escaped, number, skip bool
	token                              [48]byte
	size                               int
	output                             bool
}
type usageLevel struct {
	path, field    string
	array, wantKey bool
}

func (p *usageParser) path() string {
	if p.depth == 0 {
		return ""
	}
	top := p.stack[p.depth-1]
	if top.array {
		return top.path
	}
	if top.path == "" {
		return top.field
	}
	return top.path + "." + top.field
}
func (p *usageParser) add(b byte) {
	if p.size < len(p.token) {
		p.token[p.size] = b
	}
	p.size++
}
func (p *usageParser) feed(buf []byte, m *jobMeter, ms int64) {
	for _, c := range buf {
		if p.sse {
			if c == '\n' {
				p.prefix = 0
				continue
			}
			if p.prefix < 0 {
				continue
			}
			if p.prefix < 5 {
				if c == "data:"[p.prefix] {
					p.prefix++
				} else {
					p.prefix = -1
				}
				continue
			}
		}
		if p.skip {
			if c == '\n' {
				p.skip = false
			}
			continue
		}
		if p.quoted {
			if p.escaped {
				p.escaped = false
				continue
			}
			if c == '"' {
				p.quoted = false
				if p.key && p.depth > 0 {
					l := &p.stack[p.depth-1]
					l.field = "?"
					if p.size < len(p.token) {
						l.field = string(p.token[:p.size])
					}
					l.wantKey = false
				}
				continue
			}
			if p.output {
				if m.detail.FirstOutputMS == nil {
					v := ms
					m.detail.FirstOutputMS = &v
					if p.stream {
						m.detail.FirstTokenMS = &v
					}
				}
				m.lastOutput = ms
				p.output = false
			}
			if c == '\\' {
				p.escaped = true
				if p.key {
					p.size = len(p.token)
				}
				continue
			}
			if p.key {
				if c == '.' {
					p.size = len(p.token)
				} else {
					p.add(c)
				}
			}
			continue
		}
		if p.number {
			if c >= '0' && c <= '9' || c == '.' || c == 'e' || c == 'E' || c == '-' || c == '+' {
				p.add(c)
				continue
			}
			if p.size < len(p.token) {
				m.numeric(p.path(), string(p.token[:p.size]))
			}
			p.number = false
		}
		switch c {
		case '{', '[':
			if p.depth >= len(p.stack) {
				p.skip = true
				p.depth = 0
				continue
			}
			p.stack[p.depth] = usageLevel{path: p.path(), array: c == '[', wantKey: c == '{'}
			p.depth++
		case '}', ']':
			if p.depth > 0 {
				p.depth--
			}
		case ',':
			if p.depth > 0 {
				l := &p.stack[p.depth-1]
				l.wantKey = !l.array
			}
		case '"':
			p.quoted = true
			p.size = 0
			p.key = p.depth > 0 && p.stack[p.depth-1].wantKey
			p.output = !p.key && isOutputField(p.path())
		default:
			if c >= '0' && c <= '9' || c == '-' {
				p.size = 0
				p.number = true
				p.add(c)
			}
		}
	}
}

func isOutputField(path string) bool {
	switch path {
	case "choices.delta.content", "choices.delta.reasoning", "choices.delta.reasoning_content", "choices.delta.tool_calls.function.arguments",
		"choices.text", "choices.message.content", "choices.message.reasoning_content", "choices.message.tool_calls.function.arguments",
		"delta", "delta.text", "delta.thinking", "delta.partial_json", "content.text", "content.thinking", "output.content.text",
		"response.output.content.text", "message.content", "message.thinking", "response", "content":
		return true
	}
	return false
}

func (m *jobMeter) numeric(path, raw string) {
	d := &m.detail
	switch path {
	case "timings.predicted_per_second", "timings.predicted_ms", "eval_duration":
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || math.IsInf(v, 0) || v > 1<<53-1 {
			return
		}
		if path == "timings.predicted_per_second" {
			d.TokensPerSecond = &v
			return
		}
		if path == "eval_duration" {
			v /= 1e6
		}
		duration := int64(v)
		d.GenerationMS = &duration
		return
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 || v > 1<<53-1 {
		return
	}
	switch path {
	case "usage.prompt_tokens", "usage.input_tokens", "response.usage.input_tokens", "message.usage.input_tokens", "prompt_eval_count", "timings.prompt_n":
		d.Input = &v
	case "usage.completion_tokens", "usage.output_tokens", "response.usage.output_tokens", "message.usage.output_tokens", "eval_count", "timings.predicted_n":
		d.Output = &v
	case "usage.total_tokens", "response.usage.total_tokens":
		d.Total = &v
	case "usage.completion_tokens_details.reasoning_tokens", "usage.output_tokens_details.reasoning_tokens", "response.usage.output_tokens_details.reasoning_tokens", "usage.reasoning_tokens":
		d.Reasoning = &v
	}
}
