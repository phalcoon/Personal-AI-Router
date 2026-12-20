// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"nvpair-shared/engines"
)

// Only the final node knows the loaded model behind an alias. Keep this
// transport inside prepareModelTransport so a cold load completes first.
func needsEffortCheck(r *http.Request) bool {
	return r.Method == http.MethodPost && (r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/v1/responses") && r.Header.Get("Content-Encoding") == ""
}

type effortTransport struct {
	next   http.RoundTripper
	facade *facade
	model  string
	body   []byte
}

func (f *facade) reasoningTransport(next http.RoundTripper, r *http.Request, model string, body []byte) http.RoundTripper {
	studioChat := f.profile.Name == engines.NameLMStudio && r.URL.Path == "/v1/chat/completions"
	if model == "" || !needsEffortCheck(r) || (!studioChat && !bytes.Contains(body, []byte("reasoning"))) {
		return next
	}
	target, ok := f.localBackendTarget()
	if !ok || target.Host != r.URL.Host || r.URL.Scheme != "http" {
		return next
	}
	return effortTransport{next, f, model, body}
}

func (t effortTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	studioChat := t.facade.profile.Name == engines.NameLMStudio && r.URL.Path == "/v1/chat/completions"
	var caps *effortSupport
	lookup := func() effortSupport {
		if caps == nil {
			c := t.facade.reasoning.lookup(r.Context(), t.next, t.facade.profile.Name, effortKey{r.URL.Host, t.model, studioChat})
			caps = &c
		}
		return *caps
	}
	var body []byte
	if studioChat {
		body = studioChatBody(t.body, lookup)
	} else {
		body = adaptEffort(t.body, lookup)
	}
	if len(body) > 0 && !bytes.Equal(body, t.body) {
		if r.Body != nil {
			r.Body.Close()
		}
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.GetBody = nil
		r.ContentLength = int64(len(body))
		r.Header.Del("Content-Length")
		r.Header.Del("Content-MD5")
		r.Header.Del("Digest")
	}
	resp, err := t.next.RoundTrip(r)
	if studioChat && err == nil && resp.StatusCode == http.StatusBadRequest {
		reportStudioRejection(resp)
	}
	return resp, err
}

type effortSupport struct {
	levels   []string
	disabled bool
}

// Empty capability lists are ambiguous. Only an explicit negative declaration
// authorizes removal. Never turn a request for no thinking into thinking.
func (c effortSupport) choose(requested string) string {
	if slices.Contains(c.levels, requested) {
		return requested
	}
	if requested == "off" || requested == "none" {
		for _, v := range []string{"off", "none"} {
			if slices.Contains(c.levels, v) {
				return v
			}
		}
		return requested
	}
	order := []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	i := slices.Index(order, requested)
	if i < 0 {
		return requested
	}
	for distance := 1; distance < len(order); distance++ {
		for _, j := range []int{i + distance, i - distance} {
			if j >= 0 && j < len(order) && slices.Contains(c.levels, order[j]) {
				return order[j]
			}
		}
	}
	return requested
}

// Only decode protocol objects. Do not interpret similarly named fields in
// messages, tool definitions, or generated text. RawMessage preserves numbers.
func adaptEffort(body []byte, lookup func() effortSupport) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return body
	}
	changed := false
	adjust := func(fields map[string]json.RawMessage, key string) bool {
		v, ok := fields[key]
		if !ok {
			return false
		}
		var effort string
		if json.Unmarshal(v, &effort) != nil || effort == "" {
			return false
		}
		caps := lookup()
		if caps.disabled {
			delete(fields, key)
			return true
		}
		mapped := caps.choose(effort)
		if mapped == effort {
			return false
		}
		fields[key], _ = json.Marshal(mapped)
		return true
	}
	changed = adjust(obj, "reasoning_effort")
	for _, item := range []struct{ parent, key string }{{"reasoning", "effort"}, {"chat_template_kwargs", "reasoning_effort"}} {
		raw, ok := obj[item.parent]
		if !ok {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || !adjust(fields, item.key) {
			continue
		}
		if len(fields) == 0 {
			delete(obj, item.parent)
		} else {
			obj[item.parent], _ = json.Marshal(fields)
		}
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

type reasoningCache struct {
	mu         sync.Mutex
	generation uint64
	entries    map[effortKey]effortEntry
}
type effortKey struct {
	host, model string
	studioChat  bool
}
type effortEntry struct {
	support effortSupport
	expires time.Time
}

func (c *reasoningCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.entries = nil
}
func (c *reasoningCache) lookup(ctx context.Context, tr http.RoundTripper, engine string, key effortKey) effortSupport {
	c.mu.Lock()
	cached, ok := c.entries[key]
	generation := c.generation
	c.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.support
	}
	probe, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	support := discoverEffort(probe, tr, engine, key)
	if ctx.Err() != nil {
		return support
	}
	ttl := time.Minute
	if !support.disabled && len(support.levels) == 0 {
		ttl = 5 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return effortSupport{}
	}
	if c.entries == nil || len(c.entries) >= 128 {
		c.entries = make(map[effortKey]effortEntry)
	}
	c.entries[key] = effortEntry{support, time.Now().Add(ttl)}
	return support
}

// Use the engine's metadata only. Never forward client headers, follow
// redirects, or execute a model-supplied template.
func discoverEffort(ctx context.Context, tr http.RoundTripper, engine string, key effortKey) effortSupport {
	host, model := key.host, key.model
	get := func(path string, dst any) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+path, nil)
		if err != nil {
			return false
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		const limit = 2 << 20
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		return err == nil && len(b) <= limit && json.Unmarshal(b, dst) == nil
	}
	type info struct {
		ID       string            `json:"id"`
		Slug     string            `json:"slug"`
		Levels   []json.RawMessage `json:"supported_reasoning_levels"`
		Supports *bool             `json:"supports_reasoning"`
	}
	if key.studioChat {
		var native struct {
			Models []struct {
				Key          string
				Capabilities struct {
					Reasoning struct {
						Options []string `json:"allowed_options"`
					}
				}
			}
		}
		if get("/api/v1/models", &native) {
			for _, m := range native.Models {
				if m.Key == model {
					var levels []string
					for _, option := range m.Capabilities.Reasoning.Options {
						switch option {
						case "off", "none":
							levels = append(levels, "none")
						case "minimal", "low", "medium", "high", "xhigh":
							levels = append(levels, option)
						}
					}
					if len(levels) > 0 {
						return effortSupport{levels: levels}
					}
				}
			}
		}
	}
	var catalog struct{ Data, Models []info }
	var disabled bool
	if get("/v1/models", &catalog) {
		for _, m := range append(catalog.Data, catalog.Models...) {
			if m.ID != model && m.Slug != model {
				continue
			}
			disabled = disabled || (m.Supports != nil && !*m.Supports)
			var levels []string
			for _, raw := range m.Levels {
				var level string
				if json.Unmarshal(raw, &level) != nil {
					var item struct {
						Effort string `json:"effort"`
					}
					if json.Unmarshal(raw, &item) != nil {
						continue
					}
					level = item.Effort
				}
				if level != "" {
					levels = append(levels, level)
				}
			}
			if len(levels) > 0 {
				return effortSupport{levels: levels}
			}
		}
	}
	if engine == engines.NameIKLlama || engine == engines.NameLlamaCPP {
		var props struct {
			Alias    string `json:"model_alias"`
			Name     string `json:"model_name"`
			Template string `json:"chat_template"`
		}
		if get("/props", &props) && (props.Alias == model || (props.Alias == "" && props.Name == model)) {
			if match := effortGuard.FindStringSubmatch(props.Template); match != nil {
				var levels []string
				for _, v := range strings.Split(match[1], ",") {
					if level := strings.Trim(v, " \n\t\r'\""); level != "" {
						levels = append(levels, level)
					}
				}
				if len(levels) > 0 {
					return effortSupport{levels: levels}
				}
			}
		}
	}
	return effortSupport{disabled: disabled}
}

var effortGuard = regexp.MustCompile(`\breasoning_effort\s+not\s+in\s*[\[(]((?:\s*['"][a-z]+['"]\s*,?)+)[\])]`)
