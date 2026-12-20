// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workloadstore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJobMetadata_PrivacyAcrossHistoryAndRotations(t *testing.T) {
	raw := json.RawMessage(`{"id":"job","state":"completed","engine":"basalt","model":"public","originatedFrom":"gateway","scheduledOn":"executor","createdAt":1699999999000,"completedAt":1699999999900,"prompt":"private-context","error":"private-failure","detail":{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","applicationId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","keyId":"cccccccccccccccccccccccccccccccc","application":"Example","clientIp":"127.0.0.1","apiKey":"private-key","authorization":"private-header","reasoning":"private-thought","inputTokens":0,"outputTokens":4,"response":"private-output","attempts":[{"number":1,"node":"executor","engine":"ikllama","model":"resolved","outcome":"completed","tools":"private-tools","attachments":"private-file"}]}}`)
	in, ok := ParseIncoming(raw)
	require.True(t, ok)
	path := filepath.Join(t.TempDir(), "history.json")
	s := newStoreAt(path, testNow)
	require.True(t, s.Apply(in))
	require.NoError(t, s.Flush())
	require.NoError(t, s.Checkpoint())
	for _, file := range []string{path, path + ".1"} {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NotContains(t, string(data), "private-")
		require.Contains(t, string(data), `"application":"Example"`)
		require.Contains(t, string(data), `"inputTokens":0`)
		require.Contains(t, string(data), `"model":"resolved"`)
	}
	restored := newStoreAt(path, testNow)
	require.NoError(t, restored.Load())
	rec, ok := restored.Get("gateway", "job")
	require.True(t, ok)
	require.NotContains(t, string(rec.Info), "private-")
	require.Contains(t, string(rec.Info), `"outputTokens":4`)
}
