// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { ActivityFrame } from '@/shared/types/gateway'
import type { EngineType, EngineStatusData, EngineModels } from '@/shared/types/engines'
import type { Workload } from '@/shared/types/workloads'
import type { NodeMetricsHistory } from '@/ui/stores/metrics.store'

export type Target = { node: string; engine: EngineType; model: string }
export type Point = {
    at: number
    running: number
    decode?: number
    prefill?: number
    util?: number
}
export type Series = Target & {
    state: string
    frame?: ActivityFrame
    points: Point[]
    hardware: string
    last?: number
    missing: boolean
}
export function seriesKey(t: Target) {
    return JSON.stringify([t.node, t.engine, t.model])
}

export function sampleNode(
    node: string,
    now: number,
    engines: EngineStatusData[],
    models: EngineModels[],
    jobs: Iterable<Workload>,
    metrics: NodeMetricsHistory | undefined,
    frame: ActivityFrame | undefined,
    previous: Series[],
    focus: Target | null
) {
    const rows = new Map<string, Series>()
    const gpu =
        metrics?.gpuUtilization
            .map(g => g.data.at(-1))
            .filter(p => p && now - p.timestamp < 5000)
            .map(p => p?.value ?? 0) ?? []
    const cpu = metrics?.cpuUtilization.at(-1)
    const util = gpu.length
        ? Math.max(...gpu)
        : cpu && now - cpu.timestamp < 5000
          ? cpu.value
          : undefined
    const prior = new Map(previous.map(s => [seriesKey(s), s]))
    function row(engine: EngineType, model: string) {
        const target = { node, engine, model }
        const key = seriesKey(target)
        let s = rows.get(key)
        if (!s) {
            const status = engines.find(e => e.engineType === engine)?.processStatus
            const live = engine === 'basalt' && frame?.model === model ? frame : undefined
            const loaded = models
                .find(m => m.engineType === engine)
                ?.models.find(m => m.name === model)?.status
            const missing = engine === 'basalt' && !frame && status === 'running'
            const state =
                live?.state ??
                (missing && prior.get(key)?.frame
                    ? 'stale'
                    : loaded === 'loading' || status === 'starting'
                      ? 'loading'
                      : status === 'awaiting-model'
                        ? 'unloaded'
                        : status === 'running'
                          ? 'idle'
                          : 'unavailable')
            const point: Point = {
                at: now,
                running: 0,
                decode: live?.decode,
                prefill: live?.prefill,
                util
            }
            // Never reinterpret a previous map's slots as PAIR Jobs after
            // disconnect, or carry routing history across a mode change.
            const old = prior.get(key)
            const points =
                old && old.frame?.kind === live?.kind
                    ? old.points.filter(p => now - p.at < 36000).slice(-35)
                    : []
            s = {
                ...target,
                state,
                frame: live,
                points: [...points, point],
                hardware: gpu.length ? 'GPU' : 'CPU',
                missing
            }
            rows.set(key, s)
        }
        return s
    }
    if (frame) row('basalt', frame.model)
    if (focus?.node === node && focus.model) row(focus.engine, focus.model)
    for (const job of jobs) {
        const attempt = job.detail?.attempts.at(-1)
        if ((attempt?.node || job.scheduledOn) !== node) continue
        const running = job.state === 'running'
        if (!running && (!job.completedAt || now - job.completedAt > 36000)) continue
        const s = row(attempt?.engine ?? job.engine, attempt?.model ?? job.model)
        const p = s.points[s.points.length - 1]
        if (running) {
            p.running++
            if (!s.frame) s.state = 'running'
        } else if (job.completedAt && job.completedAt > (s.last ?? 0)) {
            s.last = job.completedAt
            if (!s.frame && job.completedAt > (s.points.at(-2)?.at ?? now - 1000))
                p.decode = job.detail?.tokensPerSecond ?? undefined
            if (s.state === 'idle' && now - job.completedAt < 5000 && !p.running)
                s.state = 'completed'
        }
    }
    for (const e of engines) {
        const engine = e.engineType
        if (!['running', 'awaiting-model', 'starting'].includes(e.processStatus)) continue
        if (engine === 'basalt' && frame) continue
        for (const m of models.find(m => m.engineType === engine)?.models ?? []) {
            if (m.status === 'loaded' || m.status === 'loading') row(engine, m.name)
        }
        if (!Array.from(rows.values()).some(r => r.engine === engine)) {
            const lastModel =
                engine === 'basalt'
                    ? previous.find(s => s.engine === engine && (s.frame || s.state === 'stale'))
                          ?.model
                    : undefined
            row(engine, lastModel ?? '')
        }
    }
    for (const s of rows.values()) {
        const p = s.points[s.points.length - 1]
        p.running = s.frame?.busy ?? p.running
        if (
            s.missing &&
            previous.some(old => old.engine === 'basalt' && (old.frame || old.state === 'stale'))
        )
            s.state = 'stale'
    }
    return Array.from(rows.values())
        .filter(
            s => !focus || (focus.engine === s.engine && (!focus.model || s.model === focus.model))
        )
        .sort((a, b) => score(b) - score(a))
        .slice(0, 24)
}
function score(s: Series) {
    return (
        (s.points.at(-1)?.running ?? 0) +
        (s.frame?.busy ?? 0) +
        (s.frame ? 0.5 : 0) +
        (s.last ? 0.25 : 0)
    )
}
export function activityCells(s: Series) {
    const f = s.frame
    if (f?.kind === 'experts') {
        const sorted = [...f.rates].sort((a, b) => a - b)
        const base = sorted[57] ?? 0
        const high = sorted[564] || sorted.at(-1) || 0
        return f.rates.map(r =>
            r === 0 ? 0 : high <= base ? 1 : Math.min(1, Math.max(0, (r - base) / (high - base)))
        )
    }
    if (f?.kind === 'weights') return f.tiers
    // Each column is one observed sample. Lower eight cells count requests,
    // upper eight show whole-node load only while this model was active.
    const cells = new Array<number>(576).fill(0)
    s.points.forEach((p, i) => {
        const x = 36 - s.points.length + i
        for (let y = 0; y < 8; y++) {
            if (y < p.running) cells[(15 - y) * 36 + x] = 1
            if (p.running && p.util !== undefined && y * 12.5 < p.util)
                cells[(7 - y) * 36 + x] = 0.55
        }
    })
    return cells
}
