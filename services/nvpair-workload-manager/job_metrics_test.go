// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJobMetrics_PairedRelayFiltersContentAndDeduplicatesRetries(t *testing.T) {
	self, peer := newPinnedPeerMeshes(t)
	var received []*Workload
	srv := NewServer(0, newDedupIndex(100), self, func(w *Workload) error {
		received = append(received, w)
		return nil
	}, func(string, string) error { return nil })
	post := serveEventsOverMTLS(t, srv, self, peer)
	sender := NewManager(NewCodec(codecNop{}), 0, "5088aeab-21ea-4eec-8df5-75e2f4fa017b", t.TempDir())
	raw := json.RawMessage(`{
		"extra":"private-cookie",
		"workloadInfo":{
			"id":"job","engine":"basalt","state":"completed","model":"public",
			"originatedFrom":"5088aeab-21ea-4eec-8df5-75e2f4fa017b","scheduledOn":"executor",
			"seq":6,"body":"private-chat","error":"private-upstream",
			"detail":{
				"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","applicationId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				"keyId":"cccccccccccccccccccccccccccccccc","application":"Example","outputTokens":12,
				"secret":"private-credential","attempts":[
					{"number":1,"engine":"basalt","node":"a","model":"first","outcome":"retry","http":503},
					{"number":2,"node":"executor","engine":"ikllama","model":"second","outcome":"completed","raw":"private-response"}
				]
			}
		}
	}`)
	sender.handleLocalLifecycle(&Message{Method: "workload:completed", Params: raw})
	require.Len(t, sender.broadcastCh, 1)
	frame := <-sender.broadcastCh
	require.NotContains(t, string(frame), "private-")
	require.Equal(t, http.StatusOK, post(frame))
	require.Equal(t, http.StatusOK, post(frame))
	require.Len(t, received, 1)
	d := received[0].Detail
	require.NotNil(t, d)
	require.Equal(t, "Example", d.Application)
	require.Len(t, d.Attempts, 2)
	require.Equal(t, "ikllama", d.Attempts[1].Engine)
	require.NotNil(t, d.Output)
	require.EqualValues(t, 12, *d.Output)
}
