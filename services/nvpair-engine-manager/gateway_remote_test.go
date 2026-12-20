// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nvpair-shared/clustertrust"
	settings "nvpair-shared/enginesettings"
)

func TestGatewayRemote_UsesPinnedCallerAndCannotForwardAnotherHop(t *testing.T) {
	const owner = "4140221c-aea8-4e64-85e4-5958b0fc89fe"
	const replica = "27326dc1-39af-4275-8d8b-2bdd80114175"
	a, certA := settingsMesh(t, owner)
	b, certB := settingsMesh(t, replica)
	settingsPin(t, a, replica, certB)
	settingsPin(t, b, owner, certA)
	mesh := clustertrust.Open(a)
	exec := settingsExecutor(t, false)
	exec.settingsParent = func(ctx context.Context, method string, p settings.Request, caller string) (json.RawMessage, error) {
		assert.Equal(t, "gateway", method)
		assert.Empty(t, p.NodeID)
		assert.Equal(t, replica, caller)
		if assert.NotNil(t, p.Gateway) {
			assert.Equal(t, "snapshot", p.Gateway.Action)
		}
		return json.RawMessage(`{"version":1}`), nil
	}
	server := httptest.NewUnstartedServer((&controlServer{exec: exec, mesh: mesh}).mux())
	server.TLS = mesh.ServerTLSConfig()
	server.StartTLS()
	defer server.Close()
	config, ok := clustertrust.Open(b).ClientTLSConfig(owner)
	require.True(t, ok)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: config}}
	defer client.CloseIdleConnections()
	resp, err := client.Post(server.URL+settingsPath+"gateway", "application/json", strings.NewReader(`{"nodeId":"other","gateway":{"action":"snapshot"}}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}
