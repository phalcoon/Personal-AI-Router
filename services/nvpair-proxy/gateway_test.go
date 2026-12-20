// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gatewayTestKey = "test-only-0123456789abcdef0123456789abcdef"

func gatewayFixture(t *testing.T) (gatewayConfig, string) {
	t.Helper()
	keys := filepath.Join(t.TempDir(), "keys")
	require.NoError(t, os.WriteFile(keys, []byte(gatewayTestKey), 0600))
	config := gatewayConfig{Listen: netip.MustParseAddrPort("10.1.2.3:18443"), Network: netip.MustParsePrefix("10.1.2.0/24"), Engines: []string{"basalt", "ikllama"}}
	require.NoError(t, config.validate())
	return config, keys
}

func TestGateway_RejectsRequestsBeforeRouting(t *testing.T) {
	c, keys := gatewayFixture(t)
	handler := c.handler(keys, func(string) http.Handler { t.Fatal("unexpected facade lookup"); return nil })
	reject := func(name, method, path, remote, token string, status int) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(method, path, nil)
			r.RemoteAddr = remote
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			assert.Equal(t, status, w.Code)
		})
	}
	const local = "10.1.2.4:443"
	reject("outside subnet", http.MethodGet, "/v1/models", "10.1.3.4:443", gatewayTestKey, http.StatusForbidden)
	reject("missing key", http.MethodGet, "/v1/models", local, "", http.StatusUnauthorized)
	reject("wrong key", http.MethodGet, "/v1/models", local, strings.Repeat("z", 40), http.StatusUnauthorized)
	reject("engine control", http.MethodPost, "/v1/models/load", local, gatewayTestKey, http.StatusNotFound)
	reject("disabled engine", http.MethodGet, "/ollama/v1/models", local, gatewayTestKey, http.StatusNotFound)
	reject("encoded slash", http.MethodGet, "/v1%2fmodels", local, gatewayTestKey, http.StatusNotFound)
	reject("query", http.MethodGet, "/v1/models?token=abc", local, gatewayTestKey, http.StatusNotFound)
	reject("wrong method", http.MethodPost, "/v1/models", local, gatewayTestKey, http.StatusNotFound)
	require.NoError(t, os.WriteFile(keys, []byte(strings.Repeat("x", 40)), 0600))
	reject("revoked key", http.MethodGet, "/v1/models", local, gatewayTestKey, http.StatusUnauthorized)
}

func TestGateway_RoutesOnlySanitizedRequests(t *testing.T) {
	c, keys := gatewayFixture(t)
	check := func(name, method, path, engine, wantPath string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			handler := c.handler(keys, func(got string) http.Handler {
				assert.Equal(t, engine, got)
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, wantPath, r.URL.Path)
					assert.Equal(t, wantPath, r.RequestURI)
					assert.Equal(t, http.Header{"Accept": {"text/event-stream"}}, r.Header)
					w.(http.Flusher).Flush()
					_, err := w.Write([]byte("data: [DONE]\n\n"))
					assert.NoError(t, err)
				})
			})
			r := httptest.NewRequest(method, path, nil)
			r.RemoteAddr = "10.1.2.4:443"
			r.Header.Set("Authorization", "Bearer "+gatewayTestKey)
			r.Header.Set("Cookie", "private")
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("Accept", "text/event-stream")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			assert.True(t, w.Flushed)
			assert.Equal(t, "data: [DONE]\n\n", w.Body.String())
		})
	}
	check("default models", http.MethodGet, "/v1/models", "basalt", "/v1/models")
	check("streaming chat", http.MethodPost, "/ikllama/v1/chat/completions", "ikllama", "/v1/chat/completions")
}
