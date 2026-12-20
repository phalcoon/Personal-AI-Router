// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// @vitest-environment jsdom

import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import WorkloadNodeConnections from '@/ui/components/Workloads/WorkloadNodeConnections'

vi.mock('@/ui/stores/workloads.store', () => {
    const jobs = [
        { id: 'one', scheduledOn: 'node', state: 'running' },
        { id: 'two', scheduledOn: 'node', state: 'queued' }
    ]
    return { useDisplayedJobs: () => jobs }
})

it('moves only running beads, reuses geometry and suspends animation while hidden', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
    vi.stubGlobal('matchMedia', () => Object.assign(new EventTarget(), { matches: false }))
    vi.stubGlobal(
        'ResizeObserver',
        class {
            observe = vi.fn()
            disconnect = vi.fn()
        }
    )
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const point = vi.fn((x: number) => ({ x, y: 0 }))
    Object.defineProperties(SVGElement.prototype, {
        getTotalLength: { configurable: true, value: () => 100 },
        getPointAtLength: { configurable: true, value: point }
    })
    const fixture = document.createElement('div')
    fixture.innerHTML =
        '<div data-node-id="node"></div><div data-workload-id="one"></div><div data-workload-id="two"></div>'
    const mount = document.createElement('div')
    fixture.append(mount)
    document.body.append(fixture)
    const root = createRoot(mount)
    try {
        await act(() => root.render(createElement(WorkloadNodeConnections, {})))
        await act(() => {
            vi.advanceTimersByTime(100)
        })
        expect(mount.querySelectorAll('[data-bead]')).toHaveLength(1)
        expect(mount.querySelectorAll('.queue-line')).toHaveLength(1)
        const bead = mount.querySelector('[data-bead]')!
        const initial = bead.getAttribute('transform')
        point.mockClear()
        await act(() => {
            vi.advanceTimersByTime(250)
        })
        expect(bead.getAttribute('transform')).not.toBe(initial)
        expect(point).not.toHaveBeenCalled()
        hidden.mockReturnValue(true)
        document.dispatchEvent(new Event('visibilitychange'))
        expect(vi.getTimerCount()).toBe(0)
        hidden.mockReturnValue(false)
        document.dispatchEvent(new Event('visibilitychange'))
        expect(vi.getTimerCount()).toBe(1)
    } finally {
        await act(() => root.unmount())
        fixture.remove()
        Reflect.deleteProperty(SVGElement.prototype, 'getTotalLength')
        Reflect.deleteProperty(SVGElement.prototype, 'getPointAtLength')
        hidden.mockRestore()
        vi.unstubAllGlobals()
        vi.useRealTimers()
    }
})
