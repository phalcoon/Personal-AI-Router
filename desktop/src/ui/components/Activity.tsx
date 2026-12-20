// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react'
import { Button, Flex, Stack, Text } from '@nvidia/foundations-react-core'
import type { NodeItem } from '@/shared/types/nodes'
import type { ActivityFrame } from '@/shared/types/gateway'
import { EngineDisplayNames } from '@/shared/constants/engines'
import { useNodesStore } from '@/ui/stores/nodes.store'
import { useEngineStatusStore } from '@/ui/stores/engine-status.store'
import { useEngineModelsStore } from '@/ui/stores/engine-models.store'
import { updateSlots, useWorkloadsStore } from '@/ui/stores/workloads.store'
import { useMetricsStore } from '@/ui/stores/metrics.store'
import { useOverviewUiStore } from '@/ui/stores/overview-ui.store'
import { activityCells, sampleNode, seriesKey, type Series, type Point } from '@/ui/utils/activity'

const placement = ['#76b900', '#85c6bb', '#8290a5', '#e4ac5f']
const palette = Array.from({ length: 65 }, (_, i) => {
    const t = i / 64
    return (
        'rgb(' +
        Math.round(36 + 146 * t * t) +
        ',' +
        Math.round(43 + 211 * t) +
        ',' +
        Math.round(45 + 21 * t) +
        ')'
    )
})
function HexMap({ series, compact }: { series: Series; compact: boolean }) {
    const ref = useRef<HTMLCanvasElement>(null)
    const heat = useRef(new Float32Array(576))
    const kind = series.frame?.kind ?? 'inference'
    const idle = ['unloaded', 'asleep'].includes(series.state)
    useEffect(() => {
        const canvas = ref.current
        const ctx = canvas?.getContext('2d')
        if (!ctx || !canvas) return
        const motion = window.matchMedia('(prefers-reduced-motion: reduce)')
        const target = activityCells(series)
        const hex = new Path2D()
        for (let j = 0; j < 6; j++) {
            const angle = ((j * 60 - 30) * Math.PI) / 180
            hex.lineTo(6.15 * Math.cos(angle), 6.15 * Math.sin(angle))
        }
        hex.closePath()
        let timer = 0
        function paint() {
            if (!ctx || !canvas || document.hidden) return
            ctx.setTransform(canvas.width / 440, 0, 0, canvas.height / 172, 0, 0)
            ctx.clearRect(0, 0, 440, 172)
            let fading = false
            const sweep = ((performance.now() / 240) % 46) - 5
            for (let i = 0; i < 576; i++) {
                const col = i % 36,
                    row = Math.floor(i / 36)
                const h = target[i]
                let level = h
                if (idle)
                    level = motion.matches ? 0 : 0.135 * Math.max(0, 1 - Math.abs(col - sweep) / 5)
                else if (kind === 'experts' && !motion.matches) {
                    level = Math.max(h, heat.current[i] * (compact ? 0.38 : 0.88))
                    if (level - h > 0.02) fading = true
                }
                heat.current[i] = level
                ctx.fillStyle = kind === 'weights' ? placement[h] : palette[Math.round(level * 64)]
                const x = 7 + col * 12 + (row % 2) * 6,
                    y = 8 + row * 10.4
                ctx.translate(x, y)
                ctx.fill(hex)
                if (kind === 'experts' && level > 0.97) {
                    ctx.strokeStyle = '#d8ff89'
                    ctx.lineWidth = 0.85
                    ctx.stroke(hex)
                }
                ctx.translate(-x, -y)
            }
            if (!compact && !motion.matches && (idle || fading))
                timer = window.setTimeout(paint, 125)
        }
        function reset() {
            window.clearTimeout(timer)
            paint()
        }
        motion.addEventListener('change', reset)
        paint()
        return () => {
            window.clearTimeout(timer)
            motion.removeEventListener('change', reset)
        }
    }, [series, compact, idle, kind])
    return (
        <canvas
            ref={ref}
            width={compact ? 440 : 880}
            height={compact ? 172 : 344}
            role="img"
            aria-label={idle ? 'Idle sweep' : kind + ' map · ' + series.state}
            style={{
                width: compact ? 104 : '100%',
                height: 'auto',
                display: 'block',
                maxWidth: '100%'
            }}
        />
    )
}

function Rate({ points, metric }: { points: Point[]; metric: 'decode' | 'prefill' }) {
    const values = points.map(p => p[metric])
    const current = values.at(-1)
    const value = current ?? values.findLast(v => v !== undefined)
    const peak = Math.max(1, ...values.map(v => v ?? 0))
    return (
        <Stack gap="1" className="min-w-0">
            <Text kind="body/regular/sm" className="text-subtle-color">
                {metric === 'decode' ? 'Decode' : 'Prefill'}
                {current === undefined && value !== undefined ? ' · last' : ''}
            </Text>
            <div className="tabular-nums">
                <span
                    style={{
                        fontSize: 'clamp(20px,2vw,32px)',
                        fontWeight: 600,
                        color: current !== undefined ? '#b4ed63' : undefined
                    }}
                >
                    {value === undefined
                        ? '—'
                        : value.toLocaleString(undefined, { maximumFractionDigits: 1 })}
                </span>{' '}
                <Text kind="body/regular/sm">tok/s</Text>
            </div>
            <svg
                width="100%"
                height="38"
                preserveAspectRatio="none"
                viewBox="0 0 144 38"
                aria-hidden="true"
            >
                <path d="M0 37H144 M0 19H144 M0 1H144" stroke="currentColor" opacity=".12" />
                {values.map((v, i) =>
                    v === undefined ? null : (
                        <rect
                            key={points[i].at}
                            x={(36 - values.length + i) * 4}
                            y={36 - (v / peak) * 33}
                            width="3"
                            height={1 + (v / peak) * 33}
                            fill={metric === 'decode' ? '#93ce42' : '#68c1a2'}
                        />
                    )
                )}
            </svg>
        </Stack>
    )
}

function Monitor({ s, compact }: { s: Series; compact: boolean }) {
    const open = useOverviewUiStore(st => st.openActivity)
    const f = s.frame
    const kind = f?.kind ?? 'inference'
    const current = s.points[s.points.length - 1]
    const busy = Math.max(f?.busy ?? 0, current.running)
    const title = EngineDisplayNames[s.engine] + (s.model ? ' · ' + s.model : '')
    const mode =
        kind === 'experts'
            ? 'Expert routing'
            : kind === 'weights'
              ? 'Weight placement'
              : 'Inference'
    const state = s.state === 'asleep' || s.state === 'unloaded' ? 'Idle sweep · unloaded' : s.state
    const focus = () => open({ node: s.node, engine: s.engine, model: s.model })
    if (compact)
        return (
            <Flex align="center" gap="2" wrap="wrap" className="min-w-0">
                <HexMap key={kind} compact series={s} />
                <Button size="small" kind="tertiary" onClick={focus}>
                    {EngineDisplayNames[s.engine]} · {state}
                    {f?.busy !== undefined && ` · ${f.busy}/${f.slots} busy`}
                    {f?.queued ? ` · ${f.queued} queued` : ''} ›
                </Button>
            </Flex>
        )
    return (
        <Stack className="pair-paper p-4 min-w-0" gap="3">
            <Flex align="center" justify="between" gap="2">
                <Text kind="body/semibold/md" className="break-all">
                    {title}
                </Text>
                <Button kind="tertiary" size="small" onClick={focus}>
                    Focus
                </Button>
            </Flex>
            <Flex align="center" gap="2" wrap="wrap">
                <Text kind="body/semibold/sm">
                    {state.charAt(0).toUpperCase() + state.slice(1)}
                </Text>
                <Text kind="body/regular/sm">
                    {f?.slots !== undefined
                        ? f.busy + ' / ' + f.slots + ' slots busy'
                        : current.running + ' PAIR jobs'}
                    {f?.queued !== undefined && ` · ${f.queued} queued`}
                    {busy > 1 ? ' · Shared activity' : ''}
                </Text>
                {s.missing && <Text kind="body/regular/sm">Basalt stream unavailable</Text>}
            </Flex>
            <div
                style={{
                    display: 'grid',
                    gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%,265px),1fr))',
                    alignItems: 'center',
                    gap: 20
                }}
            >
                <div className="grid grid-cols-2 gap-4">
                    <Rate points={s.points} metric="decode" />
                    <Rate points={s.points} metric="prefill" />
                    <div className="col-span-2">
                        <Text kind="body/regular/sm" className="text-subtle-color">
                            {current.util === undefined
                                ? 'Hardware unavailable'
                                : s.hardware +
                                  ' · ' +
                                  current.util.toFixed(0) +
                                  '% node utilization'}{' '}
                            · {s.points.length} samples
                        </Text>
                    </div>
                </div>
                <Stack gap="2" className="min-w-0">
                    <Text kind="body/semibold/sm">{mode}</Text>
                    <HexMap key={kind} series={s} compact={false} />
                    {kind === 'weights' ? (
                        <Flex gap="3" wrap="wrap">
                            {['VRAM', 'Peer', 'RAM', 'SSD'].map((v, i) => (
                                <span key={v} style={{ color: placement[i] }}>
                                    ● {v}
                                </span>
                            ))}
                        </Flex>
                    ) : (
                        <Text kind="body/regular/sm" className="text-subtle-color">
                            {kind === 'experts'
                                ? '576 groups · brighter cells received more lookups'
                                : state.startsWith('Idle sweep')
                                  ? 'Decorative sweep · no inference'
                                  : 'Newest at right · jobs below, node load above during work'}
                        </Text>
                    )}
                </Stack>
            </div>
        </Stack>
    )
}

export function NodeActivity({ node, compact = false }: { node: NodeItem; compact?: boolean }) {
    const view = useRef<HTMLDivElement>(null)
    const focus = useOverviewUiStore(s => (compact ? null : s.activityTarget))
    const [series, setSeries] = useState<Series[]>([])
    useEffect(() => {
        const el = view.current
        if (!el || node.status === 'offline') return
        let visible = false,
            disposed = false,
            timer = 0,
            generation = 0
        let frame: ActivityFrame | undefined
        let last = 0
        let lastSample: number | undefined
        let expiry = 0
        function clearSlots() {
            window.clearTimeout(expiry)
            if (compact) updateSlots(node.id)
        }
        const enabled = () => visible && !disposed && !document.hidden
        async function tick() {
            if (!enabled()) return
            const run = generation
            const started = Date.now()
            const engines = Array.from(
                useEngineStatusStore.getState().statusByNode.get(node.id)?.values() ?? []
            )
            const basalt =
                (!focus || focus.engine === 'basalt') &&
                engines.some(e => e.engineType === 'basalt' && e.processStatus === 'running')
            if (basalt) {
                try {
                    const { activity } = await window.pairApi.gateway({
                        action: 'activity',
                        target: node.id
                    })
                    if (run !== generation || !enabled()) return
                    if (activity && activity.sample !== lastSample) {
                        frame = activity
                        lastSample = frame.sample
                        last = Date.now()
                        if (compact) {
                            updateSlots(node.id, frame)
                            window.clearTimeout(expiry)
                            expiry = window.setTimeout(clearSlots, 3200)
                        }
                    }
                } catch {
                    // Continue with Jobs and hardware if the engine stream is unavailable.
                }
            }
            if (run !== generation || !enabled()) return
            const now = Date.now()
            if (!basalt || now - last > 3200) frame = undefined
            if (!frame) clearSlots()
            const models = Array.from(useEngineModelsStore.getState().models.values()).filter(
                m => m.nodeId === node.id
            )
            const jobs = useWorkloadsStore.getState().workloads
            const metrics = useMetricsStore.getState().nodeMetrics.get(node.id)
            const current = frame
            setSeries(prev =>
                sampleNode(
                    node.id,
                    now,
                    engines,
                    models,
                    jobs.values(),
                    metrics,
                    current,
                    prev,
                    focus
                )
            )
            timer = window.setTimeout(() => void tick(), Math.max(100, 1000 - (now - started)))
        }
        function resume() {
            generation++
            window.clearTimeout(timer)
            if (enabled()) {
                if (el) el.style.minHeight = '1px'
                void tick()
            } else {
                if (el) el.style.minHeight = Math.max(1, el.offsetHeight) + 'px'
                setSeries([])
                lastSample = undefined
                clearSlots()
                frame = undefined
            }
        }
        const observer = new IntersectionObserver(entries => {
            visible = entries.some(e => e.isIntersecting)
            resume()
        })
        observer.observe(el)
        document.addEventListener('visibilitychange', resume)
        return () => {
            disposed = true
            clearSlots()
            observer.disconnect()
            window.clearTimeout(timer)
            document.removeEventListener('visibilitychange', resume)
        }
    }, [node.id, node.status, focus, compact])
    const rows = compact ? series.slice(0, 1) : series
    return (
        <div ref={view} style={{ minHeight: 1 }} className="min-w-0">
            {!compact && (
                <Text kind="body/bold/md">
                    {node.name}
                    {node.status === 'offline' ? ' · Offline' : ''}
                </Text>
            )}
            {node.status !== 'offline' && (
                <div className={compact ? '' : 'grid gap-3 mt-2'}>
                    {rows.map(s => (
                        <Monitor key={seriesKey(s)} s={s} compact={compact} />
                    ))}
                    {!compact && !rows.length && (
                        <Text kind="body/regular/sm">No active engines reporting</Text>
                    )}
                </div>
            )}
        </div>
    )
}

export default function Activity() {
    const nodes = useNodesStore(s => s.nodes)
    const focus = useOverviewUiStore(s => s.activityTarget)
    const open = useOverviewUiStore(s => s.openActivity)
    const panel = useRef<HTMLDivElement>(null)
    const [full, setFull] = useState(false)
    const [error, setError] = useState(false)
    useEffect(() => {
        const sync = () => setFull(document.fullscreenElement === panel.current)
        document.addEventListener('fullscreenchange', sync)
        return () => document.removeEventListener('fullscreenchange', sync)
    }, [])
    const list = Array.from(nodes.values()).filter(n => !focus || focus.node === n.id)
    return (
        <div ref={panel} className="grow min-h-0 overflow-auto p-4 bg-surface-sunken">
            <Stack gap="4">
                <Flex justify="between" align="center" gap="2" wrap="wrap">
                    <Text kind="body/bold/md">Live activity</Text>
                    <Flex gap="2">
                        {focus && (
                            <Button size="small" kind="tertiary" onClick={() => open(null)}>
                                All nodes
                            </Button>
                        )}
                        <Button
                            size="small"
                            onClick={async () => {
                                try {
                                    if (full) await document.exitFullscreen()
                                    else await panel.current?.requestFullscreen()
                                    setError(false)
                                } catch {
                                    setError(true)
                                }
                            }}
                        >
                            {full ? 'Exit full screen' : 'Full screen'}
                        </Button>
                    </Flex>
                </Flex>
                {error && <Text>Full screen unavailable in this window.</Text>}
                {!list.length && <Text>Node unavailable</Text>}
                {list.map(n => (
                    <NodeActivity key={n.id} node={n} />
                ))}
            </Stack>
        </div>
    )
}
