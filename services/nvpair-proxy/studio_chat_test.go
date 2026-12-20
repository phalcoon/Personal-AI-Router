// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStudioChat_UsesNativeModelOptionsForOpenAIRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/models" {
			assert.Empty(t, r.Header.Get("Authorization"))
			_, err := io.WriteString(w, `{"models":[{"key":"other","capabilities":{"reasoning":{"allowed_options":["medium"]}}},{"key":"target","capabilities":{"reasoning":{"allowed_options":["off","low","high","xhigh","on"]}}}]}`)
			assert.NoError(t, err)
			return
		}
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		_, err := io.Copy(w, r.Body)
		assert.NoError(t, err)
	}))
	defer srv.Close()
	profile, ok := profileFor("lmstudio")
	require.True(t, ok)
	p := testProxy(profile, NewDiscovery(), 1234)
	defer p.closeIdleTransports()
	f := p.soleFacade()
	n := nodeForModel(t, "local", srv.URL, "target")
	f.discovery.AddManual(n)
	require.NoError(t, f.setLocalBackend(localBackend{Engine: "lmstudio", Host: "127.0.0.1", Port: n.Port, Healthy: true}))
	for _, tc := range []struct{ input, want string }{{"medium", "high"}, {"off", "none"}, {"none", "none"}, {"max", "xhigh"}, {"low", "low"}} {
		t.Run(tc.input, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"target","reasoning_effort":"`+tc.input+`","messages":[{"content":"off"}]}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer test-only")
			req.RemoteAddr = "127.0.0.1:40123"
			rec := httptest.NewRecorder()
			f.handlePlain(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.JSONEq(t, `{"model":"target","reasoning_effort":"`+tc.want+`","messages":[{"content":"off"}]}`, rec.Body.String())
		})
	}
}

func TestStudioChat_RequiresOnlyTheNamedFunction(t *testing.T) {
	raw := []byte(`{"tools":[{"type":"function","function":{"name":"other"}},{"type":"function","function":{"name":"chosen","parameters":{"type":"object"}}}],"tool_choice":{"type":"function","function":{"name":"chosen"}},"stream":true}`)
	got := studioChatBody(raw, nil)
	assert.JSONEq(t, `{"tools":[{"type":"function","function":{"name":"chosen","parameters":{"type":"object"}}}],"tool_choice":"required","stream":true}`, string(got))
}

func TestStudioChat_PreservesUnresolvedToolSelection(t *testing.T) {
	raw := []byte(`{"tools":[],"tool_choice":{"type":"function","function":{"name":"missing"}}}`)
	assert.Equal(t, raw, studioChatBody(raw, nil))
}

func TestStudioRejection_ReportsOnlyKnownCategoriesAndPreservesResponse(t *testing.T) {
	data := `{"error":{"message":"private data","param":"reasoning_effort"}}`
	assert.Equal(t, "reasoning_effort", studioRejectionCategory([]byte(data)))
	assert.Equal(t, "other", studioRejectionCategory([]byte(`{"error":"private data"}`)))
	assert.Equal(t, "tool_choice", studioRejectionCategory([]byte(`{"error":"Invalid tool_choice type: object"}`)))
	raw := data + strings.Repeat(" ", 9000)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(raw))}
	reportStudioRejection(resp)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, raw, string(got))
}
