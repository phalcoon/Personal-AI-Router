// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import type { Workload } from '@/shared/types/workloads'
import { displayJobs } from '@/ui/utils/queue'

function burst(): Workload[] {
    return Array.from({ length: 8 }, (_, i) => ({
        id: String(i),
        model: 'test',
        engine: 'basalt',
        scheduledOn: 'worker',
        originatedFrom: 'gateway',
        state: 'running',
        createdAt: i,
        startedAt: i + 10,
        completedAt: null,
        error: null,
        requesterId: null
    }))
}
describe('Basalt queue display', () => {
    it('shows four running streams and four waiting when all eight have HTTP headers', () => {
        const jobs = burst().reverse()
        const samples = new Map([['worker', { slots: 4, busy: 4, queued: 4 }]])
        const view = displayJobs(jobs, samples)
        expect(view.filter(j => j.state === 'queued').map(j => j.id)).toEqual(['7', '6', '5', '4'])
        expect(view.filter(j => j.state === 'running')).toHaveLength(4)
        expect(jobs.every(j => j.state === 'running')).toBe(true)
    })
    it('promotes the oldest waiting request when a slot opens', () => {
        const jobs = burst().slice(1)
        const samples = new Map([['worker', { slots: 4, busy: 4, queued: 3 }]])
        expect(
            displayJobs(jobs, samples)
                .filter(j => j.state === 'running')
                .map(j => j.id)
        ).toEqual(['1', '2', '3', '4'])
    })
    it('keeps other engines, nodes and unplaced work independent', () => {
        const jobs = burst()
        jobs[4].engine = 'ollama'
        jobs[5].scheduledOn = 'elsewhere'
        jobs[6].scheduledOn = null
        jobs[6].state = 'queued'
        jobs[7].state = 'queued'
        expect(displayJobs(jobs, new Map([['worker', { slots: 4, busy: 4, queued: 1 }]]))).toEqual(
            jobs
        )
    })
    it('falls back to the proxy state when telemetry expires', () => {
        const jobs = burst()
        expect(displayJobs(jobs, new Map())).toEqual(jobs)
    })
})
