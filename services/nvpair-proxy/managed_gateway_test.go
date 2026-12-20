// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/gateway"
)

func TestManagedGateway_EnforcesKeyLifecycleAcrossTwoListeners(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		_, err := io.WriteString(w, `{"data":[{"id":"shared"},{"id":"hidden"}]}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(engine.Close)
	start := func(protocol string) (*managedGateway, gateway.Listener) {
		t.Helper()
		profile, ok := profileFor("basalt")
		require.True(t, ok)
		disc := NewDiscovery()
		disc.AddManual(nodeForModel(t, "owner", engine.URL, "shared"))
		p := newTestProxy(profile, NewCodec(&recRW{}), disc, profile.FacadePort)
		p.managed.init(t.Context(), p, t.TempDir())
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := ln.Addr().String()
		require.NoError(t, ln.Close())
		return &p.managed, gateway.Listener{Enabled: true, Listen: addr, Protocol: protocol, Network: "127.0.0.0/8"}
	}
	a, plain := start("http")
	b, secure := start("https")
	b.legacy = true
	stopped := false
	b.stopLegacy = func() { stopped = true }
	oldKeys := filepath.Join(b.dir, "keys")
	require.NoError(t, os.WriteFile(oldKeys, []byte(gatewayTestKey), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(b.dir, "config.json"), []byte("{}"), 0600))
	p := gateway.New("primary")
	p, key, err := p.Change(gateway.Command{Action: "create", Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision, Scope: "selected", Models: []string{"shared"}, Name: "client"})
	require.NoError(t, err)
	update := func(g *managedGateway, l gateway.Listener, ms int64) gateway.Report {
		t.Helper()
		report, err := g.apply(gateway.Update{Listener: l, Policy: p, Revision: 1, RemainingMS: ms})
		require.NoError(t, err)
		return report
	}
	applyBoth := func() {
		t.Helper()
		assert.True(t, update(a, plain, 60000).Online)
		assert.True(t, update(b, secure, 60000).Online)
	}
	applyBoth()
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM([]byte(update(b, secure, 60000).Certificate)))
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	t.Cleanup(client.CloseIdleConnections)
	check := func(l gateway.Listener, key, body string, status int) {
		t.Helper()
		method, path := http.MethodGet, "/v1/models"
		if body != "" {
			method, path = http.MethodPost, "/v1/chat/completions"
		}
		req, err := http.NewRequest(method, l.Protocol+"://"+l.Listen+path, strings.NewReader(body))
		require.NoError(t, err)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, status, res.StatusCode)
		if status == http.StatusOK {
			var out struct{ Data []struct{ ID string } }
			require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
			require.Len(t, out.Data, 1)
			assert.Equal(t, "shared", out.Data[0].ID)
		}
	}
	checkBoth := func(k string, code int) { t.Helper(); check(plain, k, "", code); check(secure, k, "", code) }
	checkBoth("", http.StatusUnauthorized)
	checkBoth("wrong", http.StatusUnauthorized)
	checkBoth(gatewayTestKey, http.StatusUnauthorized)
	cutover := gateway.Update{Policy: p, Listener: secure, Revision: 1, RemainingMS: 60000, Retire: true}
	_, err = b.apply(cutover)
	require.Error(t, err)
	require.FileExists(t, oldKeys)
	assert.False(t, stopped)
	checkBoth(key, http.StatusOK)
	require.Eventually(t, func() bool {
		_, err := b.apply(cutover)
		return err == nil
	}, time.Second, 10*time.Millisecond)
	assert.True(t, stopped)
	assert.NoFileExists(t, oldKeys)
	assert.NoFileExists(t, filepath.Join(b.dir, "config.json"))
	check(plain, key, `{"model":"hidden"}`, http.StatusForbidden)
	check(secure, key, `{"model":"hidden","model":"shared"}`, http.StatusForbidden)
	assert.NotEmpty(t, update(b, secure, 60000).Used)
	update(b, secure, 0)
	check(secure, key, "", http.StatusUnauthorized)
	check(plain, key, "", http.StatusOK)
	applyBoth()
	bad := secure
	bad.Custom = true
	_, err = b.apply(gateway.Update{Policy: p, Listener: bad, Revision: 2, RemainingMS: 60000})
	require.Error(t, err)
	bad = secure
	bad.Listen = plain.Listen
	_, err = b.apply(gateway.Update{Policy: p, Listener: bad, Revision: 2, RemainingMS: 60000})
	require.Error(t, err)
	checkBoth(key, http.StatusOK)
	change := func(action string) string {
		t.Helper()
		next, secret, err := p.Change(gateway.Command{Action: action, Authority: p.Authority, Revision: p.Revision, Epoch: p.Epoch, ID: p.Apps[0].ID})
		require.NoError(t, err)
		p = next
		applyBoth()
		return secret
	}
	change("disable")
	checkBoth(key, http.StatusUnauthorized)
	change("enable")
	checkBoth(key, http.StatusOK)
	rotated := change("rotate")
	checkBoth(key, http.StatusUnauthorized)
	checkBoth(rotated, http.StatusOK)
	change("revoke")
	checkBoth(rotated, http.StatusUnauthorized)
	secure.Enabled = false
	assert.False(t, update(b, secure, 60000).Online)
	check(plain, rotated, "", http.StatusUnauthorized)
	plain.Protocol = "https"
	assert.NotEmpty(t, update(a, plain, 60000).Certificate)
}

func TestManagedGateway_CustomCertificateRequiresMatchingIP(t *testing.T) {
	dir := t.TempDir()
	ip := netip.MustParseAddr("127.0.0.1")
	require.NoError(t, generateCertificate(filepath.Join(dir, "custom.crt"), filepath.Join(dir, "custom.key"), ip))
	_, public, err := gatewayCertificate(dir, ip, true)
	require.NoError(t, err)
	assert.NotContains(t, public, "PRIVATE KEY")
	_, _, err = gatewayCertificate(dir, netip.MustParseAddr("127.0.0.2"), true)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom.key"), []byte("bad"), 0600))
	_, _, err = gatewayCertificate(dir, ip, true)
	assert.Error(t, err)
}
