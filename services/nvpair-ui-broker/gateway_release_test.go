// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nvpair-shared/gateway"
	"nvpair-shared/usage"
)

func TestGatewayRelease_StreamsOnBothGateways(t *testing.T) {
	for _, engine := range gateway.DefaultOrder() {
		t.Run(engine, func(t *testing.T) {
			testReleaseStream(t, engine, "native", 0)
		})
	}
}

// Opt in explicitly with a loopback engine and its already loaded model.
func TestGatewayRelease_LiveEngine(t *testing.T) {
	port, model := os.Getenv("PAIR_TEST_CHAT_PORT"), os.Getenv("PAIR_TEST_CHAT_MODEL")
	if port == "" || model == "" {
		t.Skip("requires a running test engine")
	}
	p, err := strconv.Atoi(port)
	require.NoError(t, err)
	testReleaseStream(t, os.Getenv("PAIR_TEST_CHAT_ENGINE"), model, p)
}

func testReleaseStream(t *testing.T, engine, model string, backend int) {
	t.Helper()
	ctx := t.Context()
	a, b, port, connected := pairedGatewayFixture(t)
	if backend == 0 {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model  string
				Stream bool
			}
			if r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "native" || !body.Stream {
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"model\":\"native\",\"choices\":[{\"delta\":{\"content\":\"private-response\"}}]}\n\ndata: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)
		backend = srv.Listener.Addr().(*net.TCPAddr).Port
	}
	command := func(c gateway.Command) gateway.Status {
		t.Helper()
		c.Authority = a.nodeID
		c.Epoch = connected.Policy.Epoch
		c.Revision = connected.Policy.Revision
		out, err := b.manageGateway(ctx, c, "")
		require.NoError(t, err)
		connected = out
		return out
	}
	alias := command(gateway.Command{Action: "alias", Name: "release-alias", Members: []gateway.Member{{Engine: engine, Model: model}}})
	app := command(gateway.Command{Action: "create", Name: "Release probe", Scope: "selected", Models: []string{alias.Policy.Aliases[0].ID}})
	roots := x509.NewCertPool()
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	defer client.CloseIdleConnections()
	fetch := func(url, body string) (int, []byte) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+app.Secret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		require.NoError(t, err)
		return resp.StatusCode, data
	}
	var endpoints []string
	for _, node := range []*Broker{a, b} {
		proxy := node.getProxy()
		require.NoError(t, node.enableProxyFacade(ctx, proxy, enableFacadeRequest{Engine: engine, Port: port(), IgnorePersistedPort: true}))
		profile, ok := engineProxyProfileFor(engine)
		require.True(t, ok)
		raw := settingsJSON(map[string]any{"id": a.nodeID, "addresses": []string{"127.0.0.1"}, "port": backend, "models": []string{model}})
		_, rpcErr, err := proxy.Call(ctx, profile.addressed("node/add-manual"), raw)
		require.NoError(t, err)
		require.Nil(t, rpcErr)
		addr := "127.0.0.1:" + strconv.Itoa(port())
		out, err := node.manageGateway(ctx, gateway.Command{Action: "listener", Listener: gateway.Listener{Enabled: true, Listen: addr, Network: "127.0.0.0/8", Protocol: "https"}}, "")
		require.NoError(t, err)
		require.True(t, roots.AppendCertsFromPEM([]byte(out.Certificate)))
		url := "https://" + addr + "/v1"
		endpoints = append(endpoints, url)
		status, data := fetch(url+"/models", "")
		require.Equal(t, 200, status)
		var catalog struct{ Data []struct{ ID string } }
		require.NoError(t, json.Unmarshal(data, &catalog))
		require.Len(t, catalog.Data, 1)
		require.Equal(t, "release-alias", catalog.Data[0].ID)
		status, data = fetch(url+"/chat/completions", `{"model":"release-alias","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"Reply with just the word OK. Marker private-probe."}]}`)
		require.Equal(t, 200, status)
		require.True(t, bytes.Contains(data, []byte("[DONE]")))
		require.True(t, bytes.Contains(data, []byte("release-alias")))
		require.Eventually(t, func() bool {
			jobs := node.workloads.Snapshot()
			if len(jobs) != 1 {
				return false
			}
			var j usageJob
			return json.Unmarshal(jobs[0], &j) == nil && j.State == "completed" && j.Detail != nil && j.Detail.Application == "Release probe" && j.Origin == node.nodeID && j.Node == a.nodeID && j.Engine == engine
		}, 3*time.Second, 20*time.Millisecond)
		saved := node.workloads.Snapshot()[0]
		for _, s := range []string{"private-probe", "private-response", app.Secret} {
			require.False(t, bytes.Contains(saved, []byte(s)))
		}
	}
	b.pullUsage(ctx, connected.Policy, a.nodeID)
	q := usage.Query{Tier: 2, Group: "gateway", From: usageNow() - usage.Day, Until: usageNow() + 1}
	report, err := b.usage.report(q, nil, usageNow())
	require.NoError(t, err)
	require.Len(t, report.Rows, 2)
	require.EqualValues(t, 2, report.Totals.Completed)
	command(gateway.Command{Action: "revoke", ID: app.Policy.Apps[0].ID})
	for _, url := range endpoints {
		status, _ := fetch(url+"/models", "")
		require.Equal(t, 401, status)
	}
	// Recover the current durable policy, never the earlier credential snapshot.
	cold := gatewayCoordinator{path: a.gatewayState.path}
	require.NoError(t, cold.load(a.nodeID))
	_, valid := cold.record.Policy.Authenticate(app.Secret)
	require.False(t, valid)
}
