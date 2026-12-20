// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayPriority_OnlyAcceptsCompletePermutation(t *testing.T) {
	p := New("primary")
	require.Equal(t, []string{"basalt", "ikllama", "lmstudio", "llamacpp", "vllm", "ollama"}, p.EngineOrder)
	cmd := Command{Action: "priority", Revision: p.Revision, Epoch: p.Epoch, Authority: p.Authority}
	for _, bad := range [][]string{nil, p.EngineOrder[1:], {"basalt", "basalt", "lmstudio", "llamacpp", "vllm", "ollama"}, {"unknown", "ikllama", "lmstudio", "llamacpp", "vllm", "ollama"}} {
		cmd.EngineOrder = bad
		next, _, err := p.Change(cmd)
		require.Error(t, err)
		require.Equal(t, p, next)
	}
	cmd.EngineOrder = DefaultOrder()
	cmd.EngineOrder[0], cmd.EngineOrder[1] = cmd.EngineOrder[1], cmd.EngineOrder[0]
	next, _, err := p.Change(cmd)
	require.NoError(t, err)
	cmd.EngineOrder[0] = "mutated"
	assert.Equal(t, "ikllama", next.EngineOrder[0])
	assert.Equal(t, "basalt", p.EngineOrder[0])
	_, _, err = next.Change(cmd)
	assert.ErrorContains(t, err, "refresh")
}

func TestPolicy_OneTimeCredentialAndStableApplication(t *testing.T) {
	p := New("owner")
	create := Command{Action: "create", Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision, Name: "Automation", Scope: "selected", Models: []string{"allowed"}}
	current, key, err := p.Change(create)
	require.NoError(t, err)
	_, _, err = current.Change(create)
	require.Error(t, err)
	a, ok := current.Authenticate(key)
	require.True(t, ok)
	assert.True(t, a.Allows("allowed"))
	assert.False(t, a.Allows("hidden"))
	assert.Empty(t, a.Verifier)
	projected, err := json.Marshal(current.Public())
	require.NoError(t, err)
	assert.NotContains(t, string(projected), "verifier")
	path := filepath.Join(t.TempDir(), "policy")
	require.NoError(t, Save(path, current))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), key)
	var restored Policy
	require.NoError(t, json.Unmarshal(raw, &restored))
	require.NoError(t, restored.Validate())
	current = restored
	change := func(action string) string {
		t.Helper()
		next, secret, err := current.Change(Command{Action: action, ID: a.ID, Revision: current.Revision, Epoch: current.Epoch, Authority: current.Authority})
		require.NoError(t, err)
		current = next
		return secret
	}
	change("disable")
	_, ok = current.Authenticate(key)
	assert.False(t, ok)
	change("enable")
	_, ok = current.Authenticate(key)
	require.True(t, ok)
	rotated := change("rotate")
	_, ok = current.Authenticate(key)
	assert.False(t, ok)
	next, ok := current.Authenticate(rotated)
	require.True(t, ok)
	assert.Equal(t, a.ID, next.ID)
	assert.NotEqual(t, a.KeyID, next.KeyID)
	assert.True(t, current.MergeUsage(map[string]int64{next.KeyID: 42}, time.UnixMilli(100)))
	assert.False(t, current.MergeUsage(map[string]int64{next.KeyID: 13}, time.UnixMilli(100)))
	assert.Equal(t, int64(42), current.Apps[0].LastUsed)
	change("revoke")
	_, ok = current.Authenticate(rotated)
	assert.False(t, ok)
	assert.Empty(t, current.Apps[0].Verifier)
	_, _, err = current.Change(Command{Action: "enable", ID: a.ID, Revision: current.Revision, Epoch: current.Epoch, Authority: current.Authority})
	assert.Error(t, err)
}
