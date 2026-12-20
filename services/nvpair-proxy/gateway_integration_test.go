// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gatewayPayload = `{"model":"shared","stream":true,"messages":[{"role":"system","content":"private-system"},{"role":"user","content":"private-chat"}],"tools":[{"description":"private-tool"}],"files":["private-file"]}`

// Keep all sockets on loopback. Only substitute the simulated LAN source at
// the TLS boundary. Authentication, discovery, forwarding and IPC are real.
func gatewayCluster(t *testing.T, serve http.HandlerFunc) (*httptest.Server, *recRW, *recRW) {
	t.Helper()
	c, keys := gatewayFixture(t)
	frames, logs := &recRW{}, &recRW{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	p := NewProxy(NewCodec(frames))
	p.facades = make(map[string]*facade)
	for _, engine := range c.Engines {
		profile, ok := profileFor(engine)
		require.True(t, ok)
		disc := NewDiscovery()
		for _, id := range []string{"node-a", "node-b"} {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Empty(t, r.Header.Get("Authorization"))
				assert.Empty(t, r.Header.Get("Cookie"))
				if r.URL.Path == "/v1/models" {
					_, err := io.WriteString(w, `{"data":[{"id":"shared"},{"id":"`+engine+"-"+id+`"}]}`)
					assert.NoError(t, err)
					return
				}
				serve(w, r)
			}))
			t.Cleanup(upstream.Close)
			node := nodeForModel(t, id, upstream.URL, "shared")
			node.Models = append(node.Models, engine+"-"+id)
			disc.AddManual(node)
		}
		f := newFacade(p, profile, disc, profile.FacadePort)
		f.SetSelected("node-a")
		p.facades[engine] = f
	}
	h := c.handler(keys, p.gatewayFacade)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.1.2.4:443"
		h.ServeHTTP(w, r)
	}))
	server.Client().Timeout = 8 * time.Second
	t.Cleanup(server.Close)
	return server, frames, logs
}

func gatewayCall(t *testing.T, s *httptest.Server, ctx context.Context, path string) *http.Response {
	t.Helper()
	method := http.MethodGet
	var body io.Reader
	if !strings.HasSuffix(path, "/models") {
		method = http.MethodPost
		body = strings.NewReader(gatewayPayload)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, body)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+gatewayTestKey)
	req.Header.Set("Cookie", "private-cookie")
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, resp.Body.Close()) })
	return resp
}

func gatewayJobs(t *testing.T, frames, logs *recRW) []Workload {
	t.Helper()
	raw := frames.String()
	for _, secret := range []string{gatewayTestKey, "private-system", "private-chat", "private-tool", "private-file", "private-cookie", "private-output", "private-error", "private-reasoning"} {
		require.NotContains(t, raw, secret)
		require.NotContains(t, logs.String(), secret)
	}
	var jobs []Workload
	scan := bufio.NewScanner(strings.NewReader(raw))
	for scan.Scan() {
		var frame e2eFrame
		require.NoError(t, json.Unmarshal(scan.Bytes(), &frame))
		if !strings.HasPrefix(frame.Method, "workload:") {
			continue
		}
		var params workloadParams
		require.NoError(t, json.Unmarshal(frame.Params, &params))
		jobs = append(jobs, params.WorkloadInfo)
	}
	require.NoError(t, scan.Err())
	return jobs
}

func TestGateway_DiscoveryDeduplicatesOwnersWithinEachPrototypeRoute(t *testing.T) {
	s, frames, logs := gatewayCluster(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected inference") })
	check := func(path, engine string) {
		t.Helper()
		resp := gatewayCall(t, s, t.Context(), path)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var list struct{ Data []struct{ ID string } }
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
		var ids []string
		for _, model := range list.Data {
			ids = append(ids, model.ID)
		}
		assert.ElementsMatch(t, []string{"shared", engine + "-node-a", engine + "-node-b"}, ids)
	}
	check("/v1/models", "basalt")
	check("/ikllama/v1/models", "ikllama")
	assert.Empty(t, gatewayJobs(t, frames, logs))
}

func TestGateway_StreamsBeforeCompletionAndEmitsOneLogicalJob(t *testing.T) {
	release := make(chan struct{})
	const first = "data: {\"choices\":[{\"delta\":{\"content\":\"private-output\",\"reasoning_content\":\"private-reasoning\"}}]}\n"
	s, frames, logs := gatewayCluster(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, gatewayPayload, string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		_, err = io.WriteString(w, first+"\n")
		assert.NoError(t, err)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, err = io.WriteString(w, "data: [DONE]\n\n")
		assert.NoError(t, err)
	})
	resp := gatewayCall(t, s, t.Context(), "/v1/chat/completions")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, first, line)
	running := gatewayJobs(t, frames, logs)
	require.NotEmpty(t, running)
	assert.Equal(t, "running", running[len(running)-1].State)
	close(release)
	rest, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "\ndata: [DONE]\n\n", string(rest))
	jobs := gatewayJobs(t, frames, logs)
	require.NotEmpty(t, jobs)
	assert.Equal(t, "queued", jobs[0].State)
	assert.NotEmpty(t, jobs[0].RunID)
	terminal := 0
	for i, j := range jobs {
		assert.Equal(t, jobs[0].ID, j.ID)
		assert.Equal(t, jobs[0].RunID, j.RunID)
		assert.Equal(t, "basalt", j.Engine)
		assert.Equal(t, "shared", j.Model)
		assert.Equal(t, int64(i+1), j.Seq)
		if j.CompletedAt != nil {
			terminal++
		}
	}
	assert.Equal(t, 1, terminal)
	last := jobs[len(jobs)-1]
	assert.Equal(t, "completed", last.State)
	assert.Equal(t, "node-a", last.ScheduledOn)
}

func TestGateway_DisconnectCancelsUpstreamAndTerminatesJob(t *testing.T) {
	stopped := make(chan struct{})
	s, frames, logs := gatewayCluster(t, func(w http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(io.Discard, r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "text/event-stream")
		_, err = io.WriteString(w, "data: private-output\n\n")
		assert.NoError(t, err)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(5 * time.Second):
			t.Error("upstream still running")
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resp := gatewayCall(t, s, ctx, "/ikllama/v1/chat/completions")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cancel()
	select {
	case <-stopped:
	case <-time.After(6 * time.Second):
		t.Fatal("cancellation missing")
	}
	require.Eventually(t, func() bool { return frames.has(workloadErroredMethod) }, 3*time.Second, 10*time.Millisecond)
	s.Close()
	jobs := gatewayJobs(t, frames, logs)
	require.NotEmpty(t, jobs)
	last := jobs[len(jobs)-1]
	assert.Equal(t, "ikllama", last.Engine)
	assert.Equal(t, "cancelled", last.State)
	assert.NotNil(t, last.CompletedAt)
}

func TestGateway_UpstreamErrorBodyStaysOutOfJobsAndLogs(t *testing.T) {
	s, frames, logs := gatewayCluster(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private-error", http.StatusBadRequest)
	})
	resp := gatewayCall(t, s, t.Context(), "/v1/chat/completions")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "private-error")
	jobs := gatewayJobs(t, frames, logs)
	require.NotEmpty(t, jobs)
	last := jobs[len(jobs)-1]
	assert.Equal(t, "failed", last.State)
	require.NotNil(t, last.Error)
	assert.Equal(t, "upstream returned HTTP 400", *last.Error)
}

func TestGateway_MalformedStatusCannotLeakIntoDiagnostics(t *testing.T) {
	s, frames, logs := gatewayCluster(t, func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if !assert.NoError(t, err) {
			return
		}
		_, err = io.WriteString(conn, "private-error\r\n\r\n")
		assert.NoError(t, err)
		assert.NoError(t, conn.Close())
	})
	resp := gatewayCall(t, s, t.Context(), "/v1/chat/completions")
	require.Equal(t, http.StatusBadGateway, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "private-error")
	jobs := gatewayJobs(t, frames, logs)
	require.NotEmpty(t, jobs)
	last := jobs[len(jobs)-1]
	require.NotNil(t, last.Error)
	assert.Equal(t, "request failed", *last.Error)
}

func TestGateway_BearerKeyCannotReplaceLoopbackOrPeerTrust(t *testing.T) {
	c, keys := gatewayFixture(t)
	profile, ok := profileFor(c.Engines[0])
	require.True(t, ok)
	f := testProxy(profile, NewDiscovery(), profile.FacadePort).soleFacade()
	check := func(name string, handler http.HandlerFunc) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			r.RemoteAddr = "10.1.2.4:443"
			r.Header.Set("Authorization", "Bearer "+gatewayTestKey)
			require.True(t, gatewayAuthorized(keys, r.Header))
			w := httptest.NewRecorder()
			handler(w, r)
			assert.Equal(t, http.StatusForbidden, w.Code)
		})
	}
	check("LAN caller on plaintext facade", f.handlePlain)
	check("missing peer certificate", f.handleClusterIngress)
}
