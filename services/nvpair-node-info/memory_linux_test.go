// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxMemory_ReportsContainerRAMAndResidentWeights(t *testing.T) {
	const gib = 1 << 30
	root := fstest.MapFS{
		"proc/self/mountinfo":          {Data: []byte("12 10 0:49 /proc/meminfo /proc/meminfo rw - fuse.lxcfs lxcfs rw\n")},
		"proc/meminfo":                 {Data: []byte("MemTotal: 100663296 kB\nMemAvailable: 95420416 kB\nMapped: 0 kB\n")},
		"sys/fs/cgroup/memory.max":     {Data: []byte("max\n")},
		"sys/fs/cgroup/memory.current": {Data: fmt.Appendf(nil, "%d\n", 92*gib)},
		"sys/fs/cgroup/memory.stat":    {Data: fmt.Appendf(nil, "file %d\nfile_mapped %d\nslab_reclaimable %d\n", 86*gib, 33*gib, gib)},
	}
	m := newLinuxMemory(root)
	sample := m.snapshot()
	resp := buildResponse(nil, nil, 192*gib, *sample, "", nil)
	require.NotNil(t, resp.Memory)
	assert.Equal(t, uint64(96*gib), resp.Memory.TotalBytes)
	assert.Equal(t, uint64(38*gib), resp.Memory.UsedBytes)

	collector := &statsCollector{memory: m}
	collector.latest.Store(sample)
	collector.nvidiaUnavailable.Store(true)
	meminfo := root["proc/meminfo"]
	delete(root, "proc/meminfo")
	next := collector.decodeSnapshot()
	assert.Equal(t, uint64(96*gib), next.MemLimitBytes)
	assert.Equal(t, uint64(38*gib), next.MemUsedBytes)
	root["proc/meminfo"] = meminfo

	// The model is unmapped but the file still resides in cache.
	root["sys/fs/cgroup/memory.stat"].Data = fmt.Appendf(nil, "file %d\nfile_mapped 0\nslab_reclaimable %d\n", 86*gib, gib)
	assert.Equal(t, uint64(5*gib), m.snapshot().MemUsedBytes)
	delete(root, "sys/fs/cgroup/memory.stat")
	assert.Equal(t, uint64(5*gib), m.snapshot().MemUsedBytes)
}

func TestLinuxMemory_TracksCgroupLimitWithoutHostUsage(t *testing.T) {
	root := fstest.MapFS{
		"proc/meminfo":                 {Data: []byte("MemTotal: 65536 kB\nMemAvailable: 1024 kB\n")},
		"sys/fs/cgroup/memory.max":     {Data: []byte("8192\n")},
		"sys/fs/cgroup/memory.current": {Data: []byte("7000\n")},
		"sys/fs/cgroup/memory.stat":    {Data: []byte("file 5000\nfile_mapped 3000\nshmem 1000\n")},
	}
	m := newLinuxMemory(root)
	snap := m.snapshot()
	assert.Equal(t, uint64(8192), snap.MemLimitBytes)
	assert.Equal(t, uint64(5000), snap.MemUsedBytes)
	root["sys/fs/cgroup/memory.max"].Data = []byte("4096")
	snap = m.snapshot()
	assert.Equal(t, uint64(4096), snap.MemLimitBytes)
	assert.Equal(t, uint64(4096), snap.MemUsedBytes)
	delete(root, "sys/fs/cgroup/memory.current")
	assert.Zero(t, m.snapshot().MemUsedBytes)
}

func TestLinuxMemory_PreservesHostInventoryAndAvoidsDoubleCounting(t *testing.T) {
	root := fstest.MapFS{"proc/meminfo": {Data: []byte("MemTotal: 1000 kB\nMemAvailable: 850 kB\nAnonPages: 100 kB\nMapped: 500 kB\n")}}
	m := newLinuxMemory(root)
	snap := m.snapshot()
	assert.Zero(t, snap.MemLimitBytes)
	assert.Equal(t, uint64(600*1024), snap.MemUsedBytes)
	root["proc/meminfo"].Data = []byte("MemTotal: 1000 kB\nMemAvailable: 200 kB\nAnonPages: 100 kB\nMapped: 500 kB\n")
	assert.Equal(t, uint64(800*1024), m.snapshot().MemUsedBytes)
	delete(root, "proc/meminfo")
	assert.Zero(t, m.snapshot().MemUsedBytes)
}
