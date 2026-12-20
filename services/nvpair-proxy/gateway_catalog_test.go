// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/gateway"
	"nvpair-shared/modelrequest"
)

func TestGatewayCatalog_EnabledOnDemandInventorySurvivesIdleEngine(t *testing.T) {
	profile, ok := profileFor("vllm")
	require.True(t, ok)
	p := newTestProxy(profile, NewCodec(&recRW{}), NewDiscovery(), profile.FacadePort)
	p.managed.init(t.Context(), p, t.TempDir())
	update := modelrequest.LocalInventory{Engine: "vllm", ID: "local", Enabled: true, EnginePort: profile.EnginePortBase}
	check := func(want []string) {
		t.Helper()
		require.NoError(t, p.soleFacade().setLocalModelInventory(update))
		sources := p.managed.inventory(t.Context())
		require.Len(t, sources, 1)
		assert.Equal(t, want, sources[0].Models)
	}
	check(nil)
	update.Models = []string{}
	check([]string{})
	update.Models = []string{"downloaded"}
	check(update.Models)
	update.Enabled = false
	require.NoError(t, p.soleFacade().setLocalModelInventory(update))
	assert.Empty(t, p.managed.inventory(t.Context()))
	update.Enabled = true
	check(update.Models)
}

func TestGatewayCatalog_TwoGatewaysFollowDiscoveryAndEnforceAccess(t *testing.T) {
	p := gateway.New("primary")
	change := func(cmd gateway.Command) string {
		t.Helper()
		cmd.Authority, cmd.Epoch, cmd.Revision = p.Authority, p.Epoch, p.Revision
		next, key, err := p.Change(cmd)
		require.NoError(t, err)
		p = next
		return key
	}
	change(gateway.Command{Action: "alias", Name: "public", Members: []gateway.Member{{Engine: "basalt", Model: "native"}, {Engine: "ikllama", Model: "alternate"}}})
	change(gateway.Command{Action: "hide", ID: "hidden"})
	all := change(gateway.Command{Action: "create", Name: "all", Scope: "all"})
	selected := change(gateway.Command{Action: "create", Name: "limited", Scope: "selected", Models: []string{p.Aliases[0].ID}})
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		var in struct {
			Model  string
			Option int
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		assert.Equal(t, 42, in.Option)
		assert.NoError(t, json.NewEncoder(w).Encode(in.Model))
	}))
	t.Cleanup(engine.Close)
	build := func() *Proxy {
		t.Helper()
		proxy := NewProxy(NewCodec(&recRW{}))
		proxy.facades = map[string]*facade{}
		for _, name := range []string{"basalt", "ikllama"} {
			profile, ok := profileFor(name)
			require.True(t, ok)
			proxy.facades[name] = newFacade(proxy, profile, NewDiscovery(), profile.FacadePort)
		}
		g := &proxy.managed
		g.init(t.Context(), proxy, t.TempDir())
		g.current = gateway.Update{Policy: p, Listener: gateway.Listener{Enabled: true}}
		g.deadline = time.Now().Add(time.Minute)
		return proxy
	}
	for _, proxy := range []*Proxy{build(), build()} {
		g := &proxy.managed
		config := gatewayConfig{Network: netip.MustParsePrefix("127.0.0.0/8"), Listen: netip.MustParseAddrPort("127.0.0.1:1234"), Engines: catalogOrder}
		h := config.authorizedHandler(g.authenticate, g.dispatch)
		call := func(key, path, body string, status int) string {
			t.Helper()
			method := http.MethodGet
			if body != "" {
				method = http.MethodPost
			}
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.RemoteAddr = "127.0.0.1:5555"
			r.Header.Set("Authorization", "Bearer "+key)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			require.Equal(t, status, w.Code, w.Body.String())
			return w.Body.String()
		}
		list := func(key string, want ...string) {
			t.Helper()
			var result struct{ Data []struct{ ID string } }
			require.NoError(t, json.Unmarshal([]byte(call(key, "/v1/models", "", 200)), &result))
			require.NotNil(t, result.Data)
			var got []string
			for _, m := range result.Data {
				got = append(got, m.ID)
			}
			assert.Equal(t, want, got)
		}
		first := proxy.facadeFor("basalt").discovery
		second := proxy.facadeFor("ikllama").discovery
		a := nodeFor(t, "first", engine.URL)
		first.AddManual(a)
		call(all, "/v1/models", "", 503)
		a.Models = []string{}
		first.AddManual(a)
		list(all)
		a.Models = []string{"native", "shared", "hidden"}
		first.AddManual(a)
		b := nodeFor(t, "second", engine.URL)
		b.Models = []string{"alternate", "shared"}
		second.AddManual(b)
		list(all, "public", "shared")
		list(selected, "public")
		const path = "/v1/chat/completions"
		const body = `{"model":"public","option":42}`
		assert.JSONEq(t, `"native"`, call(selected, path, body, 200))
		call(all, path, `{"model":"native"}`, 403)
		call(all, path, `{"model":"hidden"}`, 403)
		call(selected, path, `{"model":"shared"}`, 403)
		call(selected, path, `{"model":"public","Model":"public"}`, 403)
		call(all, "/basalt"+path, body, 404)
		call(all, "/ikllama/v1/models", "", 404)
		first.RemoveManual(a.ID)
		assert.JSONEq(t, `"alternate"`, call(selected, path, body, 200))
		b.Models = []string{"shared", "installed"}
		second.AddManual(b)
		list(selected)
		list(all, "installed", "shared")
		assert.JSONEq(t, `{"code":"unavailable","error":"model temporarily unavailable"}`,
			call(selected, path, body, http.StatusServiceUnavailable))
		call(all, path, `{"model":"native"}`, http.StatusForbidden)
		call(all, path, `{"model":"hidden"}`, http.StatusForbidden)
		call(selected, path, `{"model":"ungranted"}`, http.StatusForbidden)
		second.RemoveManual(b.ID)
		call(all, path, `{"model":"installed"}`, http.StatusServiceUnavailable)
		call(selected, path, `{"model":"installed"}`, http.StatusForbidden)
		second.AddManual(b)
		first.AddManual(a)
		list(selected, "public")
		list(all, "installed", "public", "shared")
	}
}
