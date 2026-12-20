// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReasoning_MapsOnlyUnsupportedEfforts(t *testing.T) {
	caps := effortSupport{levels: []string{"low", "high", "off", "xhigh"}}
	for _, tc := range []struct{ input, want string }{
		{"medium", "high"}, {"minimal", "low"}, {"none", "off"}, {"low", "low"}, {"off", "off"}, {"high", "high"}, {"xhigh", "xhigh"}, {"future", "future"},
	} {
		t.Run(tc.input, func(t *testing.T) { assert.Equal(t, tc.want, caps.choose(tc.input)) })
	}
	assert.Equal(t, "medium", effortSupport{levels: []string{"medium", "high"}}.choose("medium"))
	assert.Equal(t, "none", effortSupport{levels: []string{"low"}}.choose("none"))
}

func TestReasoning_LeavesUnknownSupportAndUserContentAlone(t *testing.T) {
	raw := []byte(`{"reasoning":{"effort":"medium","summary":"auto"},"chat_template_kwargs":{"reasoning_effort":"medium"},"tools":[{"reasoning_effort":"medium"}],"messages":[{"content":"medium"}],"seed":9007199254740993}`)
	assert.Equal(t, raw, adaptEffort(raw, func() effortSupport { return effortSupport{} }))
	got := adaptEffort(raw, func() effortSupport { return effortSupport{levels: []string{"low", "high"}} })
	assert.JSONEq(t, `{"reasoning":{"effort":"high","summary":"auto"},"chat_template_kwargs":{"reasoning_effort":"high"},"tools":[{"reasoning_effort":"medium"}],"messages":[{"content":"medium"}],"seed":9007199254740993}`, string(got))
	assert.Contains(t, string(got), "9007199254740993")
}

func TestReasoning_UsesLoadedTemplateAndCachesPerModel(t *testing.T) {
	var props atomic.Int32
	var catalog atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			assert.Empty(t, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/models":
			catalog.Add(1)
			_, err := io.WriteString(w, `{"models":[{"slug":"a","supported_reasoning_levels":[]},{"slug":"b","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"c","supports_reasoning":false}]}`)
			assert.NoError(t, err)
		case "/props":
			props.Add(1)
			_, err := io.WriteString(w, `{"model_alias":"a","chat_template":"{%- if reasoning_effort is not none and reasoning_effort not in ('xhigh', 'high', 'low', 'off') -%}"}`)
			assert.NoError(t, err)
		case "/v1/chat/completions":
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, int64(len(raw)), r.ContentLength)
			_, err = w.Write(raw)
			assert.NoError(t, err)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()
	profile, ok := profileFor("ikllama")
	require.True(t, ok)
	p := testProxy(profile, NewDiscovery(), 18080)
	defer p.closeIdleTransports()
	f := p.soleFacade()
	n := nodeForModel(t, "local", srv.URL, "a")
	n.Models = []string{"a", "b", "c", "unknown"}
	f.discovery.AddManual(n)
	require.NoError(t, f.setLocalBackend(localBackend{Engine: "ikllama", Host: "127.0.0.1", Port: n.Port, Healthy: true}))
	run := func(model, want string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","reasoning_effort":"medium","stream":true}`))
		req.RemoteAddr = "127.0.0.1:40123"
		req.Header.Set("Authorization", "Bearer test-only")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handlePlain(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, want, rec.Body.String())
	}
	run("a", `{"model":"a","reasoning_effort":"high","stream":true}`)
	run("a", `{"model":"a","reasoning_effort":"high","stream":true}`)
	assert.Equal(t, int32(1), catalog.Load())
	assert.Equal(t, int32(1), props.Load())
	run("b", `{"model":"b","reasoning_effort":"medium","stream":true}`)
	run("unknown", `{"model":"unknown","reasoning_effort":"medium","stream":true}`)
	run("c", `{"model":"c","stream":true}`)
}
