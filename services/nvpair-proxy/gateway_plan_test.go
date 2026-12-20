// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/gateway"
)

type routingFixture struct {
	p      *Proxy
	frames *recRW
	server *httptest.Server
	key    string
	mu     sync.Mutex
	calls  []string
}

const gatewayChat = "/v1/chat/completions"
const routingPayload = `{"model":"public","stream":true,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"private-file"}}]}],"tools":[{"description":"private-tool","model":"public"}],"reasoning_effort":"high","seed":9007199254740993}`

func newRoutingFixture(t *testing.T, serve func(string, http.ResponseWriter, *http.Request), engines ...string) *routingFixture {
	t.Helper()
	x := &routingFixture{frames: &recRW{}}
	x.p = NewProxy(NewCodec(x.frames))
	x.p.facades = map[string]*facade{}
	policy := gateway.New("primary")
	var members []gateway.Member
	if len(engines) == 0 {
		engines = []string{"basalt", "ikllama"}
	}
	for _, eng := range engines {
		profile, ok := profileFor(eng)
		require.True(t, ok)
		d := NewDiscovery()
		x.p.facades[eng] = newFacade(x.p, profile, d, profile.FacadePort)
		native := eng + "-native"
		members = append(members, gateway.Member{Engine: eng, Model: native})
		nodes := []string{eng}
		if eng == "basalt" {
			nodes = []string{"a", "b"}
		}
		if eng == "ikllama" {
			nodes = []string{"c"}
		}
		for _, id := range nodes {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				payload, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, strings.Replace(routingPayload, `"public"`, `"`+native+`"`, 1), string(payload))
				assert.Empty(t, r.Header.Get("Authorization"))
				x.mu.Lock()
				x.calls = append(x.calls, id)
				x.mu.Unlock()
				serve(id, w, r)
			}))
			t.Cleanup(upstream.Close)
			d.AddManual(nodeForModel(t, id, upstream.URL, native))
		}
	}
	x.p.SetPriority([]string{"c", "a", "b"})
	policy, _, err := policy.Change(gateway.Command{Action: "alias", Name: "public", Members: members, Authority: policy.Authority, Epoch: policy.Epoch, Revision: policy.Revision})
	require.NoError(t, err)
	policy, x.key, err = policy.Change(gateway.Command{Action: "create", Name: "fixture", Scope: "selected", Models: []string{policy.Aliases[0].ID}, Authority: policy.Authority, Epoch: policy.Epoch, Revision: policy.Revision})
	require.NoError(t, err)
	g := &x.p.managed
	g.init(t.Context(), x.p, t.TempDir())
	g.current = gateway.Update{Policy: policy, Listener: gateway.Listener{Enabled: true}}
	g.deadline = time.Now().Add(time.Minute)
	config := gatewayConfig{Network: netip.MustParsePrefix("127.0.0.0/8"), Listen: netip.MustParseAddrPort("127.0.0.1:1234"), Engines: catalogOrder}
	x.server = httptest.NewServer(config.authorizedHandler(g.authenticate, g.dispatch))
	x.server.Client().Timeout = 5 * time.Second
	t.Cleanup(x.server.Close)
	return x
}
func (x *routingFixture) request(t *testing.T, ctx context.Context, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, x.server.URL+path, strings.NewReader(routingPayload))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+x.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := x.server.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}
func (x *routingFixture) check(t *testing.T, want ...string) {
	t.Helper()
	x.mu.Lock()
	assert.Equal(t, want, x.calls)
	x.mu.Unlock()
	require.Eventually(t, func() bool {
		return reservationCount(x.p, "a")+reservationCount(x.p, "b")+reservationCount(x.p, "c") == 0
	}, time.Second, time.Millisecond)
}

func TestGatewayPlan_ExhaustsPreferredOwnersBeforeFallback(t *testing.T) {
	x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		if id == "a" {
			http.Error(w, "private-error", 404)
			return
		}
		if id == "b" {
			http.Error(w, "private-error", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, `{"model":"ikllama-native","choices":[{"text":"ikllama-native","model":"untouched"}]}`)
		assert.NoError(t, err)
	})
	res := x.request(t, t.Context(), gatewayChat)
	require.Equal(t, 200, res.StatusCode)
	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"public","choices":[{"text":"ikllama-native","model":"untouched"}]}`, string(raw))
	x.check(t, "a", "b", "c")
	jobs := gatewayJobs(t, x.frames, &recRW{})
	require.NotEmpty(t, jobs)
	for _, j := range jobs {
		assert.Equal(t, jobs[0].ID, j.ID)
		assert.Equal(t, "public", j.Model)
	}
	last := jobs[len(jobs)-1]
	assert.Equal(t, "c", last.ScheduledOn)
	assert.Equal(t, "completed", last.State)
	require.NotNil(t, last.Detail)
	d := last.Detail
	assert.Equal(t, last.ID, d.RequestID)
	assert.Equal(t, "fixture", d.Application)
	assert.NotEmpty(t, d.ApplicationID)
	assert.NotEmpty(t, d.KeyID)
	assert.Equal(t, "127.0.0.1", d.ClientIP)
	assert.NotContains(t, x.frames.String(), x.key)
	require.Len(t, d.Attempts, 3)
	assert.Equal(t, "retry", d.Attempts[0].Outcome)
	assert.Equal(t, 404, d.Attempts[0].HTTP)
	assert.Equal(t, 503, d.Attempts[1].HTTP)
	assert.Equal(t, "ikllama", d.Attempts[2].Engine)
	assert.Equal(t, "ikllama-native", d.Attempts[2].Model)
	assert.Equal(t, "completed", d.Attempts[2].Outcome)
	assert.NotNil(t, d.FirstByteMS)
	assert.NotNil(t, d.FirstOutputMS)
	assert.Nil(t, d.FirstTokenMS)
	assert.Nil(t, d.Total)
}

func TestGatewayPlan_RespectsReservationsWithoutSkippingBusyEngine(t *testing.T) {
	x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		_, err := io.WriteString(w, `{"model":"basalt-native"}`)
		assert.NoError(t, err)
	})
	f := x.p.facadeFor("basalt")
	_, held := x.p.reserveCandidate(f, reservationCandidates("a", "b"))
	require.Equal(t, "a", held.nodeID)
	res := x.request(t, t.Context(), gatewayChat)
	require.Equal(t, 200, res.StatusCode)
	x.p.releaseReservation(held)
	x.check(t, "b")
}

func TestGatewayPlan_PriorityAndRouteCapabilities(t *testing.T) {
	x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		_, err := io.WriteString(w, `{"model":"native"}`)
		assert.NoError(t, err)
	})
	p := &x.p.managed.current.Policy
	p.EngineOrder[0], p.EngineOrder[1] = p.EngineOrder[1], p.EngineOrder[0]
	for _, path := range []string{gatewayChat, "/v1/completions", "/v1/embeddings", "/v1/responses", "/v1/messages", "/v1/messages/count_tokens"} {
		res := x.request(t, t.Context(), path)
		require.Equal(t, 200, res.StatusCode)
		_, err := io.Copy(io.Discard, res.Body)
		require.NoError(t, err)
	}
	x.check(t, "c", "c", "c", "c", "a", "a")
}

func TestGatewayPlan_ProfilesEnforceTheirOwnInferenceRoutes(t *testing.T) {
	for _, engine := range gateway.DefaultOrder() {
		t.Run(engine, func(t *testing.T) {
			x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, err := io.WriteString(w, `{"model":"native"}`)
				assert.NoError(t, err)
			}, engine)
			for _, path := range []string{gatewayChat, "/v1/completions", "/v1/embeddings", "/v1/responses", "/v1/messages", "/v1/messages/count_tokens"} {
				supported := true
				switch path {
				case "/v1/messages":
					supported = engine == "basalt" || engine == "lmstudio" || engine == "ollama"
				case "/v1/messages/count_tokens":
					supported = engine == "basalt"
				}
				res := x.request(t, t.Context(), path)
				if !supported {
					require.Equal(t, 503, res.StatusCode, path)
					continue
				}
				require.Equal(t, 200, res.StatusCode, path)
				data, err := io.ReadAll(res.Body)
				require.NoError(t, err)
				assert.JSONEq(t, `{"model":"public"}`, string(data))
			}
		})
	}
}

func TestGatewayPlan_DropsLostOwnersBeforeRetry(t *testing.T) {
	ready := make(chan struct{})
	var x *routingFixture
	x = newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		<-ready
		if id == "a" {
			x.p.facadeFor("basalt").discovery.RemoveManual("b")
			http.Error(w, "unavailable", 503)
			return
		}
		_, err := io.WriteString(w, `{"model":"native"}`)
		assert.NoError(t, err)
	})
	close(ready)
	require.Equal(t, 200, x.request(t, t.Context(), gatewayChat).StatusCode)
	x.check(t, "a", "c")
}

func TestGatewayPlan_BoundsAttemptsAcrossEngines(t *testing.T) {
	x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", 503)
	}, gateway.DefaultOrder()...)
	require.Equal(t, 503, x.request(t, t.Context(), gatewayChat).StatusCode)
	x.check(t, "a", "b", "c", "lmstudio", "llamacpp")
}

func TestGatewayPlan_NeverRetriesClientErrors(t *testing.T) {
	for _, code := range []int{400, 401, 403, 422} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
			res := x.request(t, t.Context(), gatewayChat)
			require.Equal(t, code, res.StatusCode)
			x.check(t, "a")
			jobs := gatewayJobs(t, x.frames, &recRW{})
			require.NotEmpty(t, jobs)
			job := jobs[len(jobs)-1]
			require.NotNil(t, job.Detail)
			require.Len(t, job.Detail.Attempts, 1)
			assert.Equal(t, "failed", job.Detail.Attempts[0].Outcome)
			assert.Equal(t, "http", job.Detail.Attempts[0].Code)
			assert.Equal(t, code, job.Detail.Attempts[0].HTTP)
			assert.Nil(t, job.Detail.Output)
		})
	}
}

func TestGatewayPlan_PolicyChangePreventsFallback(t *testing.T) {
	var x *routingFixture
	ready := make(chan struct{})
	x = newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		<-ready
		g := &x.p.managed
		g.mu.Lock()
		g.current.Policy.Revision++
		g.mu.Unlock()
		http.Error(w, "unavailable", 503)
	})
	close(ready)
	require.Equal(t, 503, x.request(t, t.Context(), gatewayChat).StatusCode)
	x.check(t, "a")
}

func TestGatewayPlan_StreamsAliasWithoutReplayingInterruptedOutput(t *testing.T) {
	for _, mode := range []string{"complete", "cancel", "upstream disconnect"} {
		t.Run(mode, func(t *testing.T) {
			release := make(chan struct{})
			done := make(chan struct{})
			x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
				if id != "a" {
					w.WriteHeader(400)
					return
				}
				defer close(done)
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				_, err := io.WriteString(w, "event: response.created\r\ndata: {\"response\":\r\ndata: {\"model\":\"basalt-native\",\"output\":\"private-output\"}}\r\n\r\n")
				assert.NoError(t, err)
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				if mode == "upstream disconnect" {
					panic(http.ErrAbortHandler)
				}
				_, err = io.WriteString(w, "data: [DONE]\n\n")
				assert.NoError(t, err)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res := x.request(t, ctx, "/v1/responses")
			reader := bufio.NewReader(res.Body)
			for _, expected := range []string{"event: response.created\r\n", "data: {\"response\":\r\n", "data: {\"model\":\"public\",\"output\":\"private-output\"}}\r\n", "\r\n"} {
				line, err := reader.ReadString('\n')
				require.NoError(t, err)
				require.Equal(t, expected, line)
			}
			if mode == "cancel" {
				cancel()
			} else {
				close(release)
			}
			rest, err := io.ReadAll(reader)
			if mode == "complete" {
				require.NoError(t, err)
				assert.Equal(t, "data: [DONE]\n\n", string(rest))
			} else {
				require.Error(t, err)
				assert.Empty(t, rest)
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream still running")
			}
			x.check(t, "a")
			jobs := gatewayJobs(t, x.frames, &recRW{})
			require.NotEmpty(t, jobs)
			assert.Equal(t, map[string]string{"complete": "completed", "cancel": "cancelled", "upstream disconnect": "failed"}[mode], jobs[len(jobs)-1].State)
			job := jobs[len(jobs)-1]
			require.NotNil(t, job.Detail)
			require.Len(t, job.Detail.Attempts, 1)
			assert.Equal(t, job.State, job.Detail.Attempts[0].Outcome)
			assert.NotZero(t, job.Detail.Attempts[0].EndedAt)
		})
	}
}
