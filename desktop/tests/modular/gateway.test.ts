// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { parseGateway } from '@/electron/service-bridge/gateway'
import { gatewayCatalog } from '@/shared/gateway-catalog'
import { isSettingsWindowTab } from '@/ui/types/settings-window'

const app = {
    id: 'app',
    keyId: 'first',
    name: 'Automation',
    state: 'enabled',
    scope: 'selected',
    models: ['shared'],
    lastUsed: 0
}
const baseline = {
    policy: {
        authority: 'owner',
        epoch: 'epoch',
        version: 4,
        retention: { detail: 90, hourly: 365, daily: -1 },
        engineOrder: ['basalt', 'ikllama', 'lmstudio', 'llamacpp', 'vllm', 'ollama'],
        revision: 2,
        apps: [app]
    },
    listener: {
        listen: '127.0.0.1:18443',
        network: '127.0.0.0/8',
        protocol: 'https',
        custom: false,
        enabled: true
    },
    localRevision: 1,
    online: true,
    fresh: true,
    legacy: false,
    expires: 0
}

describe('Client Gateway settings', () => {
    it('validates benchmark timings and drops unrelated fields', () => {
        const row = {
            node: 'node',
            engine: 'lmstudio',
            model: 'model',
            at: 0,
            context: 4096,
            cold: 3.2,
            estimated: true,
            warm: 0.14,
            prompt: 2100,
            decode: 95.1,
            fullSlots: 0,
            fullRate: 0,
            ram: 4000,
            vram: 0
        }
        const benchmarks = { sources: ['node'], rows: [{ ...row, privateField: 'ignored' }] }
        expect(parseGateway({ ...baseline, benchmarks }).benchmarks?.rows).toEqual([row])
        benchmarks.rows[0].warm = -1
        expect(() => parseGateway({ ...baseline, benchmarks })).toThrow()
    })

    it('bounds activity arrays and drops unrelated stream fields', () => {
        const activity = {
            sample: 1,
            kind: 'experts',
            state: 'generating',
            model: 'native',
            rates: Array<number>(576).fill(4),
            tiers: Array<number>(576).fill(0),
            conversation: 'discard'
        }
        expect(parseGateway({ ...baseline, activity }).activity).not.toHaveProperty('conversation')
        expect(() => parseGateway({ ...baseline, activity: { ...activity, rates: [1] } })).toThrow()
        expect(() => parseGateway({ ...baseline, activity: { ...activity, decode: -1 } })).toThrow()
    })
    it('projects only usage counters and distinguishes a reported zero', () => {
        const report = {
            totals: { outputReported: 1, rateSum: 12.5, prompt: 'discard' },
            rows: null,
            stale: null,
            incomplete: true,
            since: 1
        }
        const parsed = parseGateway({ ...baseline, report })
        expect(parsed.report?.totals).toMatchObject({
            output: 0,
            outputReported: 1,
            inputReported: 0,
            rateSum: 12.5
        })
        expect(parsed.report?.totals).not.toHaveProperty('prompt')
        expect(parsed.policy.retention.daily).toBe(-1)
        expect(() =>
            parseGateway({ ...baseline, report: { ...report, totals: { attempts: -1 } } })
        ).toThrow()
        expect(() =>
            parseGateway({
                ...baseline,
                policy: { ...baseline.policy, retention: { detail: -2, hourly: 0, daily: -1 } }
            })
        ).toThrow()
    })
    it('opens as a native settings tab', () => {
        expect(isSettingsWindowTab('gateway')).toBe(true)
    })
    it('accepts the unconfigured node with no keys', () => {
        const result = parseGateway({
            ...baseline,
            policy: { authority: '', epoch: '', version: 0, revision: 0, apps: null }
        })
        expect(result.policy.apps).toEqual([])
        expect(result.secret).toBe('')
    })
    it('returns an issued key only on the response carrying it', () => {
        expect(parseGateway({ ...baseline, secret: 'mock' }).secret).toBe('mock')
        expect(parseGateway(baseline).secret).toBe('')
        expect(parseGateway(baseline).policy.apps).toEqual([app])
    })
    it('rejects an internal policy snapshot containing a verifier', () => {
        expect(() =>
            parseGateway({
                ...baseline,
                policy: { ...baseline.policy, apps: [{ ...app, verifier: 'internal' }] }
            })
        ).toThrow('Incompatible')
    })
    it('rejects incompatible policy versions', () => {
        expect(() =>
            parseGateway({ ...baseline, policy: { ...baseline.policy, version: 1 } })
        ).toThrow('Incompatible')
    })
    it('accepts a reordered engine list and rejects missing or repeated engines', () => {
        const engineOrder = [...baseline.policy.engineOrder].reverse()
        const read = (order: string[]) =>
            parseGateway({ ...baseline, policy: { ...baseline.policy, engineOrder: order } })
        expect(read(engineOrder).policy.engineOrder).toEqual(engineOrder)
        expect(() => read(engineOrder.slice(1))).toThrow('Incompatible')
        expect(() => read([...engineOrder.slice(1), engineOrder[1]])).toThrow('Incompatible')
    })
    it('retains offline members and shows one entry per authorized public name', () => {
        const alias = {
            id: '@alias/example',
            name: 'Assistant',
            members: [
                { engine: 'basalt', model: 'a' },
                { engine: 'ikllama', model: 'b' }
            ]
        }
        const status = parseGateway({
            ...baseline,
            policy: { ...baseline.policy, aliases: [alias], hidden: ['private'] },
            inventory: [
                { engine: 'basalt', node: 'one', models: ['a', 'shared', 'private'] },
                { engine: 'basalt', node: 'two', models: ['a', 'shared'] },
                { engine: 'ikllama', node: 'three', models: null },
                { engine: 'lmstudio', node: 'four', models: [] }
            ]
        })
        expect(status.inventory[2].models).toBeNull()
        expect(status.inventory[3].models).toEqual([])
        const view = gatewayCatalog(status)
        expect([...view.visible.values()]).toEqual(['Assistant', 'shared'])
        expect(view.native).toEqual(['a', 'b', 'private', 'shared'])
        expect([...view.owners.values()].map(nodes => nodes.size)).toEqual([2, 2, 1])
        expect(gatewayCatalog({ ...status, inventory: [] }).members.size).toBe(2)
    })
    it('rejects malformed inventory and empty aliases', () => {
        expect(() =>
            parseGateway({
                ...baseline,
                inventory: [{ engine: 'basalt', node: 'one', models: [42] }]
            })
        ).toThrow('Incompatible')
        expect(() =>
            parseGateway({
                ...baseline,
                policy: { ...baseline.policy, aliases: [{ id: 'a', name: 'bad', members: [] }] }
            })
        ).toThrow('Incompatible')
    })
})
