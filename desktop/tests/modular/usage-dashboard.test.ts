// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// @vitest-environment jsdom

import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import Usage from '@/ui/components/Usage'
import { parseGateway } from '@/electron/service-bridge/gateway'

it('shows incomplete coverage and drills into the selected application by stable ID', async () => {
    const totals = { completed: 2, reported: 1, tokens: 20, durationSamples: 2 }
    const response = parseGateway({
        policy: { authority: '', epoch: '', version: 0, revision: 0, apps: null },
        listener: { listen: '', network: '', protocol: 'https', custom: false, enabled: false },
        localRevision: 0,
        online: false,
        fresh: false,
        legacy: false,
        expires: 0,
        report: {
            totals,
            rows: [{ label: 'Example client', value: 'app-id', ...totals }],
            since: 0,
            incomplete: true,
            stale: ['missing-node']
        }
    })
    const gateway = vi.fn().mockResolvedValue(response)
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
    vi.stubGlobal('pairApi', { gateway })
    const host = document.body.appendChild(document.createElement('div'))
    const root = createRoot(host)
    try {
        await act(async () => root.render(createElement(Usage)))
        expect(host.textContent).toContain('Waiting for missing-node')
        expect(host.textContent).toContain('1 of 2 finished requests')
        expect(host.querySelectorAll('input[type=date]')).toHaveLength(2)
        const button = Array.from(host.querySelectorAll('button')).find(b =>
            b.textContent?.includes('Example client')
        )
        expect(button).toBeDefined()
        await act(async () => button?.click())
        expect(gateway).toHaveBeenLastCalledWith({
            action: 'usage',
            query: expect.objectContaining({
                tier: 2,
                group: 'alias',
                filter: { application: 'app-id' }
            })
        })
    } finally {
        await act(() => root.unmount())
        host.remove()
        vi.unstubAllGlobals()
    }
})
