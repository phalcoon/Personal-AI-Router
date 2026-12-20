// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nvpair-ui-broker/workloadstore"
)

func TestWorkloadPrivacy_FiltersBeforeReplayAndHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	b := &Broker{nodeID: "gateway", workloads: workloadstore.New().WithPersistence(path)}
	now := time.Now().UnixMilli()
	input := func(origin string) json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"headers": "private-authorization",
			"workloadInfo": map[string]any{
				"id": "1", "engine": "basalt", "model": "shared", "originatedFrom": origin, "scheduledOn": "executor",
				"state": "failed", "runId": "run", "seq": 3, "createdAt": now - 10, "startedAt": now - 8, "completedAt": now,
				"error": "private-upstream", "messages": []string{"private-system", "private-chat"},
				"reasoning": "private-reasoning", "output": "private-output", "tools": "private-tool", "file": "private-file",
			},
		})
		require.NoError(t, err)
		return raw
	}
	b.routeProxyWorkload("workload:errored", input(""))
	b.forwardWorkloadManagerNotification("workloads:upsert", input("peer"))
	require.Equal(t, 2, b.workloads.Len())
	replay := b.activeLocalReplayFrames()
	require.Len(t, replay, 1)
	assert.NotContains(t, string(replay[0].params), "private-")
	require.NoError(t, b.workloads.Flush())
	require.NoError(t, b.workloads.Checkpoint())
	paths, err := filepath.Glob(path + "*")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(paths), 2)
	for _, file := range paths {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "private-")
	}
	restored := workloadstore.New().WithPersistence(path)
	require.NoError(t, restored.Load())
	for _, origin := range []string{"gateway", "peer"} {
		record, ok := restored.Get(origin, "1")
		require.True(t, ok)
		var job struct {
			Model, Engine, RunID, Error, ScheduledOn string
			Seq                                      int
		}
		require.NoError(t, json.Unmarshal(record.Info, &job))
		assert.Equal(t, "shared", job.Model)
		assert.Equal(t, "basalt", job.Engine)
		assert.Equal(t, "run", job.RunID)
		assert.Equal(t, 3, job.Seq)
		assert.Equal(t, "executor", job.ScheduledOn)
		assert.Equal(t, "request failed", job.Error)
	}
}

func TestWorkloadPrivacy_RejectsNestedValuesInMetadata(t *testing.T) {
	_, ok := workloadstore.LifecycleMetadata([]byte(`{"workloadInfo":{"id":"1","originatedFrom":"node","model":{"prompt":"private-chat"}}}`))
	assert.False(t, ok)
}

func TestWorkloadPrivacy_LegacyHistoryIsFilteredOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	raw := []byte(`[{"id":"1","originatedFrom":"node","state":"failed","error":"private-message","response":"private-body"}]`)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	store := workloadstore.New().WithPersistence(path)
	require.NoError(t, store.Load())
	snapshot := store.Snapshot()
	require.Len(t, snapshot, 1)
	assert.NotContains(t, string(snapshot[0]), "private-")
	require.NoError(t, store.Flush())
}
