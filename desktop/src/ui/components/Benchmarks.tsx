// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react'
import {
    Button,
    Dropdown,
    Flex,
    Stack,
    Table,
    Text,
    TextInput
} from '@nvidia/foundations-react-core'
import type { BenchmarkReport } from '@/shared/types/gateway'
import { EngineDisplayNames, EngineManagerNames, EngineTypes } from '@/shared/constants/engines'
import getErrorString from '@/shared/utils/get-error-string'
import { useClusterInvitationsStore } from '@/ui/stores/cluster-invitations.store'
import { useConnectionStore } from '@/ui/stores/connection.store'
import { InlineErrorBanner } from '@/ui/components/InlineErrorBanner'

function engineName(name: string) {
    const type = EngineTypes.find(t => EngineManagerNames[t] === name)
    return type ? EngineDisplayNames[type] : name
}

const rate = (v: number) =>
    v > 0 ? v.toLocaleString(undefined, { maximumFractionDigits: 1 }) : '—'
const memory = (v: number) => (v ? rate(v / 1024) + ' GiB' : '—')
const latency = (v: number) => (v < 1 ? Math.round(v * 1000) + ' ms' : v.toFixed(2) + ' s')
const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export default function Benchmarks() {
    const members = useClusterInvitationsStore(s => s.members)
    const self = useConnectionStore(s => s.selfId)
    const [report, setReport] = useState<BenchmarkReport>()
    const [query, setQuery] = useState('')
    const [node, setNode] = useState('')
    const [refresh, setRefresh] = useState(0)
    const [error, setError] = useState('')
    const [loading, setLoading] = useState(true)
    useEffect(() => {
        let cancelled = false
        let timer: ReturnType<typeof setTimeout>
        async function read() {
            try {
                const result = await window.pairApi.gateway({ action: 'benchmarks' })
                if (cancelled) return
                if (!result.benchmarks)
                    throw new Error('This broker does not support benchmark reports.')
                setReport(result.benchmarks)
                setError('')
            } catch (e) {
                if (!cancelled) setError(getErrorString(e))
            } finally {
                if (!cancelled) {
                    setLoading(false)
                    timer = setTimeout(() => void read(), 30000)
                }
            }
        }
        void read()
        return () => {
            cancelled = true
            clearTimeout(timer)
        }
    }, [refresh])

    const name = (id: string) =>
        members.find(m => m.nodeUuid === id)?.name || (id === self ? 'This node' : id)
    const nodes = [
        ...new Set([
            ...(report?.sources ?? []),
            ...members.filter(m => m.state === 'member').map(m => m.nodeUuid)
        ])
    ]
    const missing = nodes.filter(id => !report?.sources.includes(id))
    const term = query.trim().toLowerCase()
    const rows = (report?.rows ?? [])
        .filter(
            r =>
                (!node || node === r.node) &&
                [r.model, name(r.node), engineName(r.engine)].some(label =>
                    label.toLowerCase().includes(term)
                )
        )
        .sort(
            (a, b) => name(a.node).localeCompare(name(b.node)) || a.engine.localeCompare(b.engine)
        )
    const groups = new Map<string, typeof rows>()
    for (const row of rows) {
        const group = groups.get(row.model) ?? []
        group.push(row)
        groups.set(row.model, group)
    }
    return (
        <div className="grow min-h-0 overflow-auto p-4">
            <Stack gap="4">
                <Flex align="center" justify="between" gap="3" className="flex-wrap">
                    <Stack gap="1">
                        <Text kind="body/bold/md">Model benchmarks</Text>
                        <Text kind="body/regular/sm">
                            {report
                                ? `${groups.size} models · ${rows.length} results`
                                : 'Cluster performance'}
                        </Text>
                    </Stack>
                    <Flex align="center" gap="2" className="flex-wrap">
                        <TextInput
                            size="small"
                            aria-label="Search benchmarks"
                            placeholder="Model, node or engine"
                            value={query}
                            onValueChange={setQuery}
                        />
                        <Dropdown
                            size="small"
                            aria-label="Filter by node"
                            items={['', ...nodes].map(id => ({
                                children: id ? name(id) : 'All nodes',
                                onSelect: () => setNode(id)
                            }))}
                        >
                            {node ? name(node) : 'All nodes'}
                        </Dropdown>
                        <Button
                            size="small"
                            kind="tertiary"
                            disabled={loading}
                            onClick={() => {
                                setLoading(true)
                                setRefresh(n => n + 1)
                            }}
                        >
                            {loading ? 'Refreshing…' : 'Refresh'}
                        </Button>
                    </Flex>
                </Flex>
                {error && <InlineErrorBanner message={error} />}
                {report && missing.length > 0 && (
                    <Text kind="body/regular/sm">
                        Benchmark data unavailable for {missing.map(name).join(', ')}.
                    </Text>
                )}
                {report && !rows.length && (
                    <Text>
                        {node && missing.includes(node)
                            ? 'This node did not respond.'
                            : term
                              ? 'No benchmarks match your search.'
                              : 'No results yet. PAIR benchmarks a model after it loads and the node becomes idle.'}
                    </Text>
                )}
                {Array.from(groups.keys())
                    .sort((a, b) => a.localeCompare(b))
                    .map(model => (
                        <Stack key={model} gap="2">
                            <Text kind="body/bold/md" className="break-all">
                                {model}
                            </Text>
                            <div className="overflow-x-auto tabular-nums whitespace-nowrap">
                                <Table
                                    hoverableRows
                                    columns={[
                                        'Node / engine',
                                        'Last benchmark',
                                        'Cold',
                                        'Warm',
                                        'Prompt',
                                        'Decode',
                                        'Full load',
                                        'Context',
                                        'RAM / VRAM'
                                    ]}
                                    rows={(groups.get(model) ?? []).map(r => ({
                                        id: JSON.stringify([r.node, r.engine, r.model]),
                                        cells: [
                                            {
                                                children: (
                                                    <Stack gap="1">
                                                        <Text kind="body/bold/sm">
                                                            {name(r.node)}
                                                        </Text>
                                                        <Text kind="body/regular/sm">
                                                            {engineName(r.engine)}
                                                        </Text>
                                                    </Stack>
                                                )
                                            },
                                            r.at > 0 ? date.format(r.at) : 'Date unknown',
                                            (r.estimated ? '≈ ' : '') + latency(r.cold),
                                            latency(r.warm),
                                            rate(r.prompt),
                                            rate(r.decode),
                                            r.fullSlots
                                                ? rate(r.fullRate) + ' × ' + r.fullSlots
                                                : '—',
                                            r.context.toLocaleString(),
                                            {
                                                children: (
                                                    <Stack gap="1">
                                                        <span>{memory(r.ram)}</span>
                                                        <span>{memory(r.vram)}</span>
                                                    </Stack>
                                                )
                                            }
                                        ]
                                    }))}
                                />
                            </div>
                        </Stack>
                    ))}
                {report && rows.length > 0 && (
                    <Text kind="body/regular/sm">
                        Cold and warm show time to first token. Speeds are in tokens per second.
                        Full load shows per-request speed × concurrent slots. ≈ marks an estimate. A
                        dash means no separate measurement. Times are local. Refreshes every 30
                        seconds.
                    </Text>
                )}
            </Stack>
        </div>
    )
}
