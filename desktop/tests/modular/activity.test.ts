// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// @vitest-environment jsdom

import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { NodeActivity } from '@/ui/components/Activity'
import { activityCells, sampleNode, type Series } from '@/ui/utils/activity'
import { useEngineStatusStore } from '@/ui/stores/engine-status.store'
import { emptyEngineStatus } from '@/shared/utils/engines'
import type { ActivityFrame } from '@/shared/types/gateway'
import type { Workload } from '@/shared/types/workloads'
import type { NodeItem } from '@/shared/types/nodes'

const node: NodeItem = {
    id: 'test',
    name: 'Fixture',
    status: 'active',
    ipAddress: '192.0.2.1',
    allIpAddresses: [],
    port: 1,
    topology: { cpu: { model: 'CPU', cores: 1, threads: 1 }, gpus: [], ram: 0, storage: [] },
    os: 'Linux'
}
const status = { ...emptyEngineStatus(node.id, 'basalt'), processStatus: 'running' as const }
const frame: ActivityFrame = {
    kind: 'experts',
    state: 'generating',
    model: 'native',
    sample: 1,
    busy: 2,
    slots: 4,
    decode: 42,
    rates: Array.from({ length: 576 }, (_, i) => i),
    tiers: Array<number>(576).fill(0)
}

it('maps observed routing relative to the busy end of the distribution', () => {
    const [s] = sampleNode(node.id, 1, [status], [], [], undefined, frame, [], null)
    const cells = activityCells(s)
    expect(cells).toHaveLength(576)
    expect(cells[0]).toBe(0)
    expect(cells[300]).toBeGreaterThan(cells[100])
    expect(cells[575]).toBe(1)
})
it('shows loading and unloaded phases without manufacturing routing cells', () => {
    for (const state of ['loading', 'unloaded']) {
        const [s] = sampleNode(
            node.id,
            1,
            [status],
            [],
            [],
            undefined,
            { state, kind: 'inference', model: '', rates: [], tiers: [], sample: 1 },
            [],
            null
        )
        expect(s.state).toBe(state)
        expect(activityCells(s).every(v => v === 0)).toBe(true)
    }
})
it('preserves reported dense placement as distinct tiers', () => {
    const tiers = Array.from({ length: 576 }, (_, i) => i % 4)
    const [s] = sampleNode(
        node.id,
        1,
        [status],
        [],
        [],
        undefined,
        { ...frame, kind: 'weights', rates: [], tiers },
        [],
        null
    )
    expect(activityCells(s)).toEqual(tiers)
})
it('clears stale routing when the state stream stops reporting', () => {
    const prev = sampleNode(node.id, 1, [status], [], [], undefined, frame, [], null)
    const [s] = sampleNode(node.id, 5000, [status], [], [], undefined, undefined, prev, null)
    expect(s.state).toBe('stale')
    expect(activityCells(s).every(v => v === 0)).toBe(true)
})
it('groups overlapping requests by the executing node and counts only measured work', () => {
    const job: Workload = {
        id: '1',
        originatedFrom: 'other',
        scheduledOn: node.id,
        state: 'running',
        engine: 'ik-llama',
        model: 'dense',
        createdAt: 1,
        startedAt: 2,
        completedAt: null,
        requesterId: null,
        error: null
    }
    const jobs = [job, { ...job, id: '2' }, { ...job, id: '3', scheduledOn: 'other' }]
    let series: Series[] = []
    for (let i = 0; i < 45; i++)
        series = sampleNode(node.id, i * 1000, [], [], jobs, undefined, undefined, series, null)
    expect(series[0].points).toHaveLength(36)
    expect(series[0].points.at(-1)?.running).toBe(2)
    expect(activityCells(series[0]).filter(Boolean)).toHaveLength(72)
    expect(series[0].points[0].decode).toBeUndefined()
})
it('suspends polling and drawing offscreen and respects reduced motion', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
    let visible = (value: boolean) => {
        void value
    }
    vi.stubGlobal(
        'IntersectionObserver',
        class {
            constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
                visible = value => callback([{ isIntersecting: value }])
            }
            observe() {
                visible(true)
            }
            disconnect = vi.fn()
        }
    )
    vi.stubGlobal('matchMedia', () => ({
        matches: true,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn()
    }))
    vi.stubGlobal(
        'Path2D',
        class {
            lineTo = vi.fn()
            closePath = vi.fn()
        }
    )
    const fill = vi.fn()
    const original = HTMLCanvasElement.prototype.getContext
    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
        configurable: true,
        value: () => ({
            fill,
            translate: vi.fn(),
            setTransform: vi.fn(),
            clearRect: vi.fn(),
            stroke: vi.fn()
        })
    })
    const gateway = vi.fn().mockResolvedValue({ activity: frame })
    vi.stubGlobal('pairApi', { gateway })
    useEngineStatusStore.setState({
        statusByNode: new Map([[node.id, new Map([['basalt', status]])]])
    })
    const host = document.body.appendChild(document.createElement('div'))
    const root = createRoot(host)
    try {
        await act(async () => root.render(createElement(NodeActivity, { node })))
        await act(async () => vi.advanceTimersByTimeAsync(1000).then(() => undefined))
        expect(host.textContent).toContain('Shared activity')
        expect(host.textContent).toContain('Expert routing')
        const drawn = fill.mock.calls.length
        expect(drawn).toBeGreaterThanOrEqual(576)
        await act(async () => vi.advanceTimersByTimeAsync(900).then(() => undefined))
        expect(fill).toHaveBeenCalledTimes(drawn)
        await act(async () => visible(false))
        const calls = gateway.mock.calls.length
        await act(async () => vi.advanceTimersByTimeAsync(5000).then(() => undefined))
        expect(gateway).toHaveBeenCalledTimes(calls)
        expect(fill).toHaveBeenCalledTimes(drawn)
        await act(async () =>
            root.render(createElement(NodeActivity, { node: { ...node, status: 'offline' } }))
        )
        expect(host.textContent).toContain('Offline')
    } finally {
        await act(() => root.unmount())
        host.remove()
        Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
            configurable: true,
            writable: true,
            value: original
        })
        useEngineStatusStore.setState({ statusByNode: new Map() })
        vi.useRealTimers()
        vi.unstubAllGlobals()
    }
})
