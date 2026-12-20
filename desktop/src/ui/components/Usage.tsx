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
import type { UsageGroup, UsageQuery, UsageStats, UsageReport } from '@/shared/types/gateway'
import { EngineDisplayNames, EngineManagerNames, EngineTypes } from '@/shared/constants/engines'
import { useClusterInvitationsStore } from '@/ui/stores/cluster-invitations.store'
import { useConnectionStore } from '@/ui/stores/connection.store'
import { InlineErrorBanner } from './InlineErrorBanner'
import getErrorString from '@/shared/utils/get-error-string'

const day = 86400000
const date = (at: number) => new Date(at).toISOString().slice(0, 10)
const groups: UsageGroup[] = [
    'application',
    'alias',
    'model',
    'engine',
    'gateway',
    'node',
    'period'
]
const labels: Record<UsageGroup, string> = {
    application: 'Application',
    alias: 'Alias / public model',
    model: 'Native model',
    engine: 'Engine',
    gateway: 'Gateway',
    node: 'Execution node',
    period: 'Period (UTC)'
}
const tiers = ['Jobs detail', 'Hourly summaries', 'Daily summaries']
const count = (n: number) => n.toLocaleString()
function mean(total: number, samples: number, unit: string) {
    return samples
        ? (total / samples).toLocaleString(undefined, { maximumFractionDigits: 1 }) + ' ' + unit
        : '—'
}
function measured(total: number, reported: number) {
    return reported ? count(total) : '—'
}
function metrics(s: UsageStats) {
    return [
        ['Active', count(s.active)],
        ['Successful', count(s.completed)],
        ['Failed', count(s.failed)],
        ['Cancelled', count(s.cancelled)],
        ['Total tokens', measured(s.tokens, s.reported)],
        ['Output speed', mean(s.rateSum, s.rateSamples, 'tok/s')],
        ['First token', mean(s.latencyMs, s.latencySamples, 'ms')],
        ['Duration', mean(s.durationMs / 1000, s.durationSamples, 's')],
        ['Input', measured(s.input, s.inputReported)],
        ['Output', measured(s.output, s.outputReported)],
        ['Reasoning', measured(s.reasoning, s.reasoningReported)],
        ['Attempts', count(s.attempts)],
        ['Failed attempts', count(s.failedAttempts)],
        ['Attempt time', count(s.attemptMs) + ' ms'],
        ['Token coverage', count(s.reported) + ' / ' + count(s.durationSamples)]
    ]
}

export default function Usage() {
    const members = useClusterInvitationsStore(s => s.members)
    const self = useConnectionStore(s => s.selfId)
    const [start, setStart] = useState(() => date(Date.now() - 6 * day))
    const [end, setEnd] = useState(() => date(Date.now()))
    const [tier, setTier] = useState(2)
    const [group, setGroup] = useState<UsageGroup>('application')
    const [filters, setFilters] = useState<{ group: UsageGroup; value: string; label: string }[]>(
        []
    )
    const [refresh, setRefresh] = useState(0)
    const [report, setReport] = useState<UsageReport>()
    const [error, setError] = useState('')
    const [disabled, setDisabled] = useState(false)
    function nodeName(id: string) {
        return members.find(n => n.nodeUuid === id)?.name || (id === self ? 'This node' : id)
    }
    function label(value: string) {
        if (group === 'node' || group === 'gateway') return nodeName(value)
        if (group === 'engine') {
            const type = EngineTypes.find(t => EngineManagerNames[t] === value)
            if (type) return EngineDisplayNames[type]
        }
        return value
    }
    useEffect(() => {
        let cancelled = false
        let timer: ReturnType<typeof setTimeout>
        setReport(undefined)
        const from = Date.parse(start),
            until = Date.parse(end) + day
        if (!(from >= 0 && until > from)) {
            setError('Choose a valid UTC date range.')
            return
        }
        const filter: UsageQuery['filter'] = {}
        for (const item of filters) filter[item.group] = item.value
        async function load() {
            try {
                const result = await window.pairApi.gateway({
                    action: 'usage',
                    query: { from, until, tier, group, filter }
                })
                if (cancelled) return
                if (!result.report) throw new Error('Usage is unavailable on this broker.')
                const r = result.policy.retention
                setDisabled([r.detail, r.hourly, r.daily][tier] === 0)
                setReport(result.report)
                setError('')
            } catch (e) {
                if (!cancelled) setError(getErrorString(e))
            }
            if (!cancelled) timer = setTimeout(() => void load(), 10000)
        }
        void load()
        return () => {
            cancelled = true
            clearTimeout(timer)
        }
    }, [start, end, tier, group, filters, refresh])
    const totals = report && metrics(report.totals)
    const waiting = report
        ? [
              ...new Set([
                  ...report.stale,
                  ...members
                      .filter(
                          m =>
                              m.state === 'member' &&
                              m.nodeUuid !== self &&
                              !report.sources.includes(m.nodeUuid)
                      )
                      .map(m => m.nodeUuid)
              ])
          ]
        : []
    return (
        <div className="grow min-h-0 overflow-auto p-4">
            <Stack gap="4">
                <Flex align="center" justify="between">
                    <Text kind="body/bold/md">Cluster usage</Text>
                    <Button size="small" kind="tertiary" onClick={() => setRefresh(n => n + 1)}>
                        Refresh
                    </Button>
                </Flex>
                <Flex align="end" gap="3" className="flex-wrap">
                    <label>
                        From (UTC)
                        <TextInput
                            size="small"
                            type="date"
                            aria-label="From (UTC)"
                            value={start}
                            onValueChange={setStart}
                        />
                    </label>
                    <label>
                        Through (UTC)
                        <TextInput
                            size="small"
                            type="date"
                            aria-label="Through (UTC)"
                            value={end}
                            onValueChange={setEnd}
                        />
                    </label>
                    <Dropdown
                        size="small"
                        aria-label="History source"
                        items={tiers.map((children, i) => ({
                            children,
                            onSelect: () => {
                                setTier(i)
                                setFilters(f => f.filter(v => v.group !== 'period'))
                            }
                        }))}
                    >
                        {tiers[tier]}
                    </Dropdown>
                    <Dropdown
                        size="small"
                        aria-label="Group by"
                        items={groups.map(g => ({
                            children: labels[g],
                            onSelect: () => setGroup(g)
                        }))}
                    >
                        By {labels[group]}
                    </Dropdown>
                </Flex>
                {filters.length > 0 && (
                    <Flex gap="2" className="flex-wrap">
                        {filters.map(f => (
                            <Button
                                key={f.group}
                                size="small"
                                onClick={() => setFilters(filters.filter(v => v !== f))}
                            >
                                {labels[f.group]} · {f.label} ×
                            </Button>
                        ))}
                    </Flex>
                )}
                {error && <InlineErrorBanner message={error} />}
                {!error && !report && <Text>Reading usage…</Text>}
                {report && totals && (
                    <>
                        {disabled ? (
                            <Text>This history tier is off. Only active requests are shown.</Text>
                        ) : (
                            (report.incomplete || waiting.length > 0) && (
                                <Text kind="body/regular/sm">
                                    Partial coverage.{' '}
                                    {report.since > Date.parse(start) &&
                                        'All sources may not cover dates before ' +
                                            new Date(report.since)
                                                .toISOString()
                                                .slice(0, 16)
                                                .replace('T', ' ') +
                                            ' UTC.'}{' '}
                                    {waiting.length > 0 &&
                                        'Waiting for ' +
                                            waiting.map(nodeName).join(', ') +
                                            '.'}{' '}
                                    {report.rows.length === 1000 &&
                                        'Showing the first 1,000 groups.'}
                                </Text>
                            )
                        )}
                        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3 tabular-nums">
                            {totals.slice(0, 8).map(([name, value]) => (
                                <Stack gap="1" key={name} className="settings-card pair-paper p-4">
                                    <Text kind="body/regular/sm">{name}</Text>
                                    <Text kind="body/bold/lg">{value}</Text>
                                </Stack>
                            ))}
                        </div>
                        <Text kind="body/regular/sm">
                            Total tokens reported for {count(report.totals.reported)} of{' '}
                            {count(report.totals.durationSamples)} finished requests. A dash
                            indicates missing measurements. Speed and times are averages over
                            reported samples.
                        </Text>
                        <Flex align="center" justify="between">
                            <Text kind="body/semibold/md">{labels[group]}</Text>
                            <Text kind="body/regular/sm">
                                Select a row label to filter the breakdown.
                            </Text>
                        </Flex>
                        {report.rows.length === 0 ? (
                            <Text>No requests match these filters.</Text>
                        ) : (
                            <div className="overflow-x-auto tabular-nums whitespace-nowrap">
                                <Table
                                    hoverableRows
                                    columns={[labels[group], ...totals.map(([name]) => name)]}
                                    rows={report.rows.map(row => ({
                                        id: group + '-' + row.value,
                                        cells: [
                                            {
                                                children: (
                                                    <Button
                                                        key="filter"
                                                        kind="tertiary"
                                                        size="small"
                                                        onClick={() => {
                                                            const next = [
                                                                ...filters.filter(
                                                                    f => f.group !== group
                                                                ),
                                                                {
                                                                    group,
                                                                    value: row.value,
                                                                    label: label(row.label)
                                                                }
                                                            ]
                                                            setFilters(next)
                                                            setGroup(
                                                                groups.find(
                                                                    g =>
                                                                        !next.some(
                                                                            f => f.group === g
                                                                        )
                                                                ) ?? group
                                                            )
                                                        }}
                                                    >
                                                        {label(row.label)}
                                                    </Button>
                                                )
                                            },
                                            ...metrics(row).map(([, v]) => v)
                                        ]
                                    }))}
                                />
                            </div>
                        )}
                        <Text kind="body/regular/sm">
                            Requests count once at the final destination. Retry work appears under
                            the engine and node that ran each attempt. Updates every 10 seconds.
                        </Text>
                    </>
                )}
            </Stack>
        </div>
    )
}
