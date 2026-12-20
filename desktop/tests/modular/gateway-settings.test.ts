// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// @vitest-environment jsdom

import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import GatewaySettings from '@/ui/components/GatewaySettings'
import type { GatewayCommand, GatewayStatus } from '@/shared/types/gateway'

const initial: GatewayStatus = {
    policy: {
        authority: 'primary',
        epoch: 'epoch',
        revision: 6,
        apps: [],
        aliases: [],
        hidden: [],
        retention: { detail: 90, hourly: 365, daily: -1 },
        engineOrder: ['basalt', 'ikllama', 'lmstudio', 'llamacpp', 'vllm', 'ollama']
    },
    listener: { enabled: false, network: '', listen: '', protocol: 'https', custom: false },
    inventory: [],
    localRevision: 1,
    online: false,
    fresh: true,
    legacy: false,
    expires: 0,
    certificate: '',
    problem: '',
    secret: ''
}

const gateway = vi.fn<(command: GatewayCommand) => Promise<GatewayStatus>>()
let root: ReturnType<typeof createRoot>
async function mount() {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
    vi.stubGlobal('pairApi', { gateway })
    vi.stubGlobal(
        'ResizeObserver',
        class {
            observe = vi.fn()
            unobserve = vi.fn()
            disconnect = vi.fn()
        }
    )
    const host = document.body.appendChild(document.createElement('div'))
    root = createRoot(host)
    gateway.mockResolvedValueOnce(initial)
    await act(async () => root.render(createElement(GatewaySettings)))
    return host
}
afterEach(async () => {
    await act(() => root.unmount())
    document.body.replaceChildren()
    vi.unstubAllGlobals()
    gateway.mockReset()
})
async function click(host: HTMLElement, label: string) {
    const button = Array.from(host.querySelectorAll<HTMLElement>('button, [role="tab"]')).find(
        b =>
            b.getAttribute('aria-label') === label ||
            b.textContent?.trim() === label ||
            (b.getAttribute('role') === 'tab' && b.textContent?.startsWith(label))
    )
    expect(button, label).toBeDefined()
    await act(async () => button?.click())
}

it('resyncs a conflicting priority edit once and waits for review before saving again', async () => {
    const host = await mount()
    const latest = { ...initial, policy: { ...initial.policy, revision: 7, hidden: ['model'] } }
    gateway
        .mockRejectedValueOnce(
            new Error(
                '-32000: remote /v1/engine-settings/gateway: HTTP 409: policy changed, refresh and retry'
            )
        )
        .mockResolvedValueOnce(latest)
    await click(host, 'Engine priority')
    await click(host, 'Move Basalt down')
    await click(host, 'Save priority')
    expect(gateway.mock.calls.map(([c]) => c.action)).toEqual(['status', 'priority', 'connect'])
    expect(gateway).toHaveBeenLastCalledWith({ action: 'connect', authority: 'primary' })
    expect(host.textContent).toContain('Revision 7')
    expect(host.textContent).toContain('Review your change')
    expect(host.textContent).not.toContain('HTTP 409')
    gateway.mockResolvedValueOnce({
        ...latest,
        policy: {
            ...latest.policy,
            revision: 8,
            engineOrder: ['ikllama', 'basalt', ...latest.policy.engineOrder.slice(2)]
        }
    })
    await click(host, 'Save priority')
    expect(gateway).toHaveBeenLastCalledWith(
        expect.objectContaining({
            action: 'priority',
            revision: 7,
            engineOrder: ['ikllama', 'basalt', ...latest.policy.engineOrder.slice(2)]
        })
    )
    expect(host.querySelectorAll('[aria-label="Move Basalt down"]')).toHaveLength(1)
    expect(host.textContent).toContain('Revision 8')
})
it('keeps the disabled listener unchanged and shows only one settings section at a time', async () => {
    const host = await mount()
    const listener = host.querySelector('[aria-label="Enable gateway"]')
    expect(listener).toBeTruthy()
    expect(listener?.closest('[hidden]')).toBeNull()
    expect(
        Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Save connection')
            ?.disabled
    ).toBe(true)
    await click(host, 'Application keys')
    expect(listener?.closest('[hidden]')).not.toBeNull()
    expect(host.querySelector('[aria-label="Application name"]')?.closest('[hidden]')).toBeNull()
    expect(gateway).toHaveBeenCalledTimes(1)
})

it('does not retry an ambiguous save or treat unrelated 409 errors as stale policy', async () => {
    const host = await mount()
    gateway.mockRejectedValueOnce(
        new Error('-32000: remote /v1/engine-settings/gateway: HTTP 409: authority unavailable')
    )
    await click(host, 'Engine priority')
    await click(host, 'Move Basalt down')
    await click(host, 'Save priority')
    expect(gateway.mock.calls.map(([c]) => c.action)).toEqual(['status', 'priority'])
    expect(host.textContent).toContain('authority unavailable')
    expect(host.textContent).not.toContain('/v1/engine-settings')
})
