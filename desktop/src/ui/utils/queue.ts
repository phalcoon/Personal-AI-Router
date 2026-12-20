// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Workload } from '@/shared/types/workloads'
import type { ActivityFrame } from '@/shared/types/gateway'

export type SlotSample = Pick<ActivityFrame, 'slots' | 'busy' | 'queued'>

// Basalt can acknowledge all streams before any slot opens. Its counters
// identify a node, not individual requests. Keep the original Jobs intact.
export function displayJobs(jobs: readonly Workload[], samples: ReadonlyMap<string, SlotSample>) {
    const groups = new Map<string, Workload[]>()
    for (const job of jobs) {
        const node = job.scheduledOn
        if (
            !node ||
            !samples.has(node) ||
            job.state !== 'running' ||
            (job.detail?.attempts.at(-1)?.engine ?? job.engine) !== 'basalt'
        )
            continue
        const group = groups.get(node) ?? []
        group.push(job)
        groups.set(node, group)
    }
    const waiting = new Set<Workload>()
    for (const [node, group] of groups) {
        const sample = samples.get(node)
        if (!sample?.slots || sample.busy === undefined) continue
        // A sample can lag the Jobs stream or include direct traffic. In
        // that case only infer the overflow beyond physical capacity.
        const limit =
            sample.queued !== undefined && sample.busy + sample.queued === group.length
                ? sample.busy
                : sample.slots
        if (group.length <= limit) continue
        group.sort((a, b) => a.createdAt - b.createdAt || a.id.localeCompare(b.id))
        for (const job of group.slice(limit)) waiting.add(job)
    }
    return jobs.map(job =>
        waiting.has(job) ? { ...job, state: 'queued' as const, startedAt: null } : job
    )
}
