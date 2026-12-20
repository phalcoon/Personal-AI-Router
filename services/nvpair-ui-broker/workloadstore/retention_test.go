// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workloadstore

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"nvpair-shared/usage"
)

func TestRetentionPreviewDisableRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	s := newStoreAt(path, testNow)
	s.ManagedHistory()
	old := mkTerm(t, "old", "origin", testNow-3*usage.Day, testNow-2*usage.Day)
	s.Apply(old)
	s.Apply(mkTerm(t, "new", "origin", testNow-100, testNow-1))
	s.Apply(mkIn(t, "live", "origin", "running", "origin", testNow-10))
	require.NoError(t, s.Flush())
	require.NoError(t, s.Checkpoint())
	r := usage.Retention{Days: usage.Days{Detail: 1}}
	removed, err := s.Retain(r, true)
	require.NoError(t, err)
	require.Len(t, removed, 1)
	require.Equal(t, 3, s.Len())
	_, err = s.Retain(r, false)
	require.NoError(t, err)
	require.False(t, s.Apply(old))
	require.Equal(t, 2, s.Len())
	off := r.Change(usage.Days{}, testNow)
	_, err = s.Retain(off, false)
	require.NoError(t, err)
	require.Equal(t, 1, s.Len())
	backup, err := readSnapshotFile(path + ".1")
	require.NoError(t, err)
	require.Empty(t, backup)
	restart := newStoreAt(path, testNow+1)
	restart.ManagedHistory()
	require.NoError(t, restart.Load())
	require.Zero(t, restart.Len())
	_, err = restart.Retain(off.Change(usage.Default(), testNow+1), false)
	require.NoError(t, err)
	require.False(t, restart.Apply(old))
}
