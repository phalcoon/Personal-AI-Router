// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io/fs"
	"math"
	"strconv"
	"strings"
)

// Sample the node's namespace root, not the PAIR service's own cgroup:
// independent inference engines may run in sibling services.
type linuxMemory struct {
	root  fs.FS
	lxcfs bool
}

func newLinuxMemory(root fs.FS) linuxMemory {
	mounts, _ := fs.ReadFile(root, "proc/self/mountinfo")
	for line := range strings.SplitSeq(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 5 && fields[4] == "/proc/meminfo" && strings.Contains(line, " - fuse.lxcfs ") {
			return linuxMemory{root: root, lxcfs: true}
		}
	}
	return linuxMemory{root: root}
}

func (m linuxMemory) counter(name string) (uint64, bool) {
	b, err := fs.ReadFile(m.root, "sys/fs/cgroup/"+name)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return v, err == nil
}

func memoryFields(data []byte, unit uint64) map[string]uint64 {
	out := make(map[string]uint64)
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if n, err := strconv.ParseUint(f[1], 10, 64); err == nil && n <= math.MaxUint64/unit {
			out[strings.TrimSuffix(f[0], ":")] = n * unit
		}
	}
	return out
}

func (m linuxMemory) snapshot() *statsSnapshot {
	snap := &statsSnapshot{}
	raw, _ := fs.ReadFile(m.root, "proc/meminfo")
	mem := memoryFields(raw, 1024)
	total := mem["MemTotal"]
	limit, bounded := m.counter("memory.max")
	bounded = bounded && limit > 0
	if m.lxcfs {
		snap.MemLimitBytes = total
	}
	if bounded {
		snap.MemLimitBytes = limit
		if total > 0 {
			snap.MemLimitBytes = min(limit, total)
		}
	}

	// A non-virtualized /proc in a limited container describes the host.
	// Never mix those usage counters with a smaller container limit.
	if !bounded || m.lxcfs {
		snap.MemUsedBytes, _ = procUsed(mem)
	}
	if !bounded && !m.lxcfs {
		return snap
	}

	current, ok := m.counter("memory.current")
	stat, err := fs.ReadFile(m.root, "sys/fs/cgroup/memory.stat")
	if ok && err == nil {
		if used, valid := chargedMemory(current, memoryFields(stat, 1)); valid {
			snap.MemUsedBytes = max(snap.MemUsedBytes, used)
		}
	}
	if snap.MemLimitBytes != 0 {
		snap.MemUsedBytes = min(snap.MemUsedBytes, snap.MemLimitBytes)
	}
	return snap
}

// The file cache includes resident mmap weights. Discount only file pages
// beyond the mapped/shared floor. Mapped pages can also be shmem, so summing
// both would count some pages twice. Swap is separate from memory.current.
func chargedMemory(current uint64, stat map[string]uint64) (uint64, bool) {
	file, haveFile := stat["file"]
	mapped, haveMapped := stat["file_mapped"]
	if !haveFile || !haveMapped || file > current {
		return 0, false
	}
	resident := min(file, max(mapped, stat["shmem"]))
	nonFile := current - file
	return nonFile - min(nonFile, stat["slab_reclaimable"]) + resident, true
}

func procUsed(mem map[string]uint64) (uint64, bool) {
	total := mem["MemTotal"]
	if total == 0 {
		return 0, false
	}
	available, ok := mem["MemAvailable"]
	if !ok || available > total {
		available, ok = mem["MemFree"]
	}
	if !ok || available > total {
		return 0, false
	}
	// MemAvailable can include reclaimable mapped files. Use anonymous and
	// mapped resident pages as a floor, not as an addition to existing usage.
	used := total - available
	anon, mapped := mem["AnonPages"], mem["Mapped"]
	if anon <= total && mapped <= total-anon {
		used = max(used, anon+mapped)
	}
	return used, true
}
