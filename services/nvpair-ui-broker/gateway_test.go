// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/gateway"
)

func TestGatewayReplica_LeaseExpiresAtSixtySecondsAndDoesNotSurviveRestart(t *testing.T) {
	g := gatewayCoordinator{path: filepath.Join(t.TempDir(), "managed.json")}
	require.NoError(t, g.load("replica"))
	now := time.Now()
	p := gateway.New("primary")
	require.NoError(t, g.accept(p, "primary", "principal", "binding", now))
	assert.Equal(t, int64(1), g.remaining(now.Add(59999*time.Millisecond)))
	assert.Zero(t, g.remaining(now.Add(time.Minute)))
	cold := gatewayCoordinator{path: g.path}
	require.NoError(t, cold.load("replica"))
	assert.Zero(t, cold.remaining(now))
	next, key, err := p.Change(gateway.Command{Action: "create", Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision, Name: "Example", Scope: "all"})
	require.NoError(t, err)
	require.NoError(t, cold.accept(next, "primary", "principal", "binding", now))
	_, ok := cold.record.Policy.Authenticate(key)
	assert.True(t, ok)
	assert.Error(t, cold.accept(p, "primary", "principal", "binding", now))
	assert.Zero(t, cold.remaining(now))
	assert.Error(t, cold.accept(next, "primary", "principal", "changed", now))
	incompatible := next
	incompatible.Version++
	assert.Error(t, cold.accept(incompatible, "primary", "principal", "binding", now))
	assert.Equal(t, next.Revision, cold.record.Policy.Revision)
}

func TestGatewayReplica_RejectsOlderPeerUntilUpgraded(t *testing.T) {
	g := gatewayCoordinator{path: filepath.Join(t.TempDir(), "managed.json")}
	require.NoError(t, g.load("replica"))
	old := gateway.New("primary")
	old.Version = 3
	require.Error(t, g.accept(old, "primary", "principal", "binding", time.Now()))
	require.Zero(t, g.remaining(time.Now()))
	old.Version = gateway.Version
	require.NoError(t, g.accept(old, "primary", "principal", "binding", time.Now()))
	require.Positive(t, g.remaining(time.Now()))
}

func TestGatewayAuthority_PersistsOnlyVerifierAndRejectsConflicts(t *testing.T) {
	b := &Broker{nodeID: "primary"}
	b.gatewayState.path = filepath.Join(t.TempDir(), "managed.json")
	status, err := b.manageGateway(t.Context(), gateway.Command{Action: "connect", Authority: "primary"}, "")
	require.NoError(t, err)
	op := gateway.Command{Action: "create", Authority: "primary", Epoch: status.Policy.Epoch, Revision: status.Policy.Revision, Name: "Example", Scope: "all"}
	created, err := b.manageGateway(t.Context(), op, "")
	require.NoError(t, err)
	require.NotEmpty(t, created.Secret)
	require.Len(t, created.Policy.Apps, 1)
	assert.Empty(t, created.Policy.Apps[0].Verifier)
	_, err = b.manageGateway(t.Context(), op, "")
	assert.Error(t, err)
	_, err = b.gatewayPeer(t.Context(), op, "unknown")
	assert.Error(t, err)
	cold := gatewayCoordinator{path: b.gatewayState.path}
	require.NoError(t, cold.load("primary"))
	_, ok := cold.record.Policy.Authenticate(created.Secret)
	assert.True(t, ok)
	assert.Empty(t, cold.status().Secret)
}
