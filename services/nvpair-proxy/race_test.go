// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRace_FirstMeaningfulOutputCancelsOtherStream(t *testing.T) {
	for _, second := range []bool{true, false} {
		t.Run(map[bool]string{true: "secondary", false: "primary"}[second], func(t *testing.T) {
			opened, stopped := make(chan struct{}), make(chan struct{})
			const win = ": keepalive\n\ndata: {\"choices\":[{\"delta\":{\"reasoning_content\":\"answer\"}}]}\n\ndata: [DONE]\n\n"
			server := func(index bool) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					assert.Equal(t, map[bool]string{false: "one", true: "two"}[index], string(body))
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					if index == second {
						select {
						case <-opened:
						case <-r.Context().Done():
							return
						}
						_, _ = io.WriteString(w, win)
						return
					}
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n")
					w.(http.Flusher).Flush()
					close(opened)
					<-r.Context().Done()
					close(stopped)
				}))
			}
			a, b := server(false), server(true)
			defer a.Close()
			defer b.Close()
			target, err := url.Parse(b.URL)
			require.NoError(t, err)
			tr := raceTransport{primary: http.DefaultTransport, secondary: http.DefaultTransport, target: candidate{url: target}, payload: []byte("two"), resolve: func(won bool) { assert.Equal(t, second, won) }}
			client := http.Client{Transport: tr, Timeout: 4 * time.Second}
			r, err := client.Post(a.URL, "application/json", strings.NewReader("one"))
			require.NoError(t, err)
			defer r.Body.Close()
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Equal(t, win, string(body))
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("loser still running")
			}
		})
	}
}

func TestRace_OnlyUsesSpareWarmCapacityNearQueueDrain(t *testing.T) {
	for _, tc := range []struct {
		name                string
		waiting             int
		warm, stream, allow bool
	}{
		{"tail", 3, true, true, true}, {"deep", 5, true, true, false}, {"cold", 1, false, true, false}, {"nonstream", 1, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &managedGateway{}
			s := &g.scheduler
			s.raceLimit = 4
			s.lastQueue = time.Now()
			s.claims = map[*finishClaim]bool{}
			for range tc.waiting {
				s.claims[&finishClaim{waiting: true, node: "one", engine: "one", model: "Qwen4-one", tokens: 96}] = true
			}
			opts := []finishOption{benchmarkOption("one", 8, 10, .1, 110), benchmarkOption("two", 1, 20, 1, 25)}
			if !tc.warm {
				opts[1].live.Loaded = ""
			}
			p := &gatewayPlan{g: g, streamChat: tc.stream}
			require.Equal(t, 0, p.choose(opts, 96))
			assert.Equal(t, tc.allow, p.spare != nil)
			assert.Equal(t, tc.allow, s.racing)
			p.release()
			assert.False(t, s.racing)
			assert.Len(t, s.claims, tc.waiting)
		})
	}
}
