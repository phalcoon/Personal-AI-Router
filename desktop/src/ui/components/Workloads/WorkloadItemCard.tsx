// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useMemo, memo, useState, useEffect, type CSSProperties } from 'react'
import { EngineDisplayNames } from '@/shared/constants/engines'
import { Button, Card, Flex, Stack, Text } from '@nvidia/foundations-react-core'
import { useOverviewUiStore } from '@/ui/stores/overview-ui.store'
import type { Workload } from '@/shared/types/workloads'
import { workloadExecutionNodeId } from '@/shared/utils/workloads'
import { useNodesStore } from '@/ui/stores/nodes.store'
import { WORKLOAD_COLOR_MAP } from '@/ui/constants/colors'
import { formatModelDisplayName } from '@/ui/utils/format-model-display-name'
import { getWorkloadColorBar } from '@/ui/utils/colors'
import { workloadNodeLabel } from '@/ui/utils/workload-labels'
import EngineIcon from '@/ui/components/EngineIcon'

const formatDate = (timestamp: number) => {
    const date = new Date(timestamp)
    const now = new Date()

    const isSameDay =
        date.getDate() === now.getDate() &&
        date.getMonth() === now.getMonth() &&
        date.getFullYear() === now.getFullYear()

    const isSameYear = date.getFullYear() === now.getFullYear()

    if (isSameDay) {
        return date.toLocaleTimeString(undefined, {
            hour: 'numeric',
            minute: '2-digit',
            second: '2-digit'
        })
    } else if (isSameYear) {
        return date.toLocaleString(undefined, {
            month: 'short',
            day: 'numeric',
            hour: 'numeric',
            minute: '2-digit',
            second: '2-digit'
        })
    } else {
        return date.toLocaleString()
    }
}

// sheen.css paints the in-flight card's corner from this property, so the card
// and its connection line share one color.
const CARD_STYLE: CSSProperties & { '--workload-in-flight-color': string } = {
    direction: 'ltr',
    '--workload-in-flight-color': WORKLOAD_COLOR_MAP.teal
}

function Elapsed({ workload }: { workload: Workload }) {
    const [now, setNow] = useState(Date.now)
    const active = workload.state === 'running' || workload.state === 'queued'
    useEffect(() => {
        if (!active) return
        const timer = window.setInterval(() => setNow(Date.now()), 1000)
        return () => window.clearInterval(timer)
    }, [active])
    const ms = Math.max(
        0,
        active
            ? now - workload.createdAt
            : (workload.detail?.elapsedMs ??
                  (workload.completedAt ?? workload.createdAt) - workload.createdAt)
    )
    return (
        <Text kind="body/regular/sm" className="text-subtle-color">
            {ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(1) + ' s'}
        </Text>
    )
}

function WorkloadItemCard({ workload, compact }: { workload: Workload; compact?: boolean }) {
    const detail = workload.detail
    const attempt = detail?.attempts.at(-1)
    const engine = attempt?.engine ?? workload.engine
    const execution = attempt?.node || workloadExecutionNodeId(workload)
    const openActivity = useOverviewUiStore(s => s.openActivity)
    const metrics = detail
        ? [
              detail.inputTokens !== null ? detail.inputTokens + ' in' : null,
              detail.outputTokens !== null ? detail.outputTokens + ' out' : null,
              detail.reasoningTokens !== null ? detail.reasoningTokens + ' reasoning' : null,
              detail.totalTokens !== null ? detail.totalTokens + ' total' : null,
              detail.tokensPerSecond !== null ? detail.tokensPerSecond.toFixed(1) + ' tok/s' : null,
              detail.firstTokenMs !== null ? 'First token ' + detail.firstTokenMs + ' ms' : null
          ]
              .filter(Boolean)
              .join(' · ')
        : ''
    // Subscribe to only this workload's execution node name. Selecting the whole
    // nodes array re-rendered every job card on any node/metrics update.
    const executionNodeText = useNodesStore(state => {
        const executionNodeId = workloadExecutionNodeId(workload)
        if (!executionNodeId) return ''
        return state.nodes.get(executionNodeId)?.name ?? executionNodeId
    })
    // Same narrow selector for the origin node (where the request entered the
    // cluster) so the card can show "Requested from <node>".
    const requestedFromNodeText = useNodesStore(state => {
        if (!workload.originatedFrom) return ''
        return state.nodes.get(workload.originatedFrom)?.name ?? workload.originatedFrom
    })
    const barColor = useMemo(() => getWorkloadColorBar(workload.state), [workload.state])

    const subtext = useMemo(() => {
        const state = workload.state
        let value = workload.createdAt
        let label = 'Created at'

        switch (state) {
            case 'queued':
                value = workload.createdAt
                label = 'Queued since'
                break
            case 'running':
                value = workload.startedAt ?? 0
                label = 'Started at'
                break
            case 'completed':
                value = workload.completedAt ?? 0
                label = 'Completed at'
                break
            case 'failed':
                value = workload.completedAt ?? 0
                label = 'Failed at'
                break
            case 'cancelled':
                value = workload.completedAt ?? 0
                label = 'Cancelled at'
                break
        }

        return (
            <Flex align="center" wrap="wrap" gap="1">
                <Text kind="body/regular/sm" className="text-subtle-color">
                    {label}
                </Text>
                <Text kind="body/regular/sm" className="text-subtle-color">
                    {formatDate(value)}
                </Text>
            </Flex>
        )
    }, [workload.state, workload.createdAt, workload.startedAt, workload.completedAt])

    const className = useMemo(() => {
        let result = `h-auto dir-ltr max-w-full min-w-0 pair-paper workload-card workload-card-${workload.state}`

        // Terminal states read as history and are dimmed; only live work keeps
        // full contrast.
        if (
            workload.state === 'failed' ||
            workload.state === 'completed' ||
            workload.state === 'cancelled'
        ) {
            result += ' card-low'
        }

        return result
    }, [workload.state])

    if (compact && (workload.state === 'running' || workload.state === 'queued')) {
        const waiting = workload.state === 'queued'
        const target = executionNodeText || 'Pending assignment'
        return (
            <Card
                className={className}
                density="compact"
                style={CARD_STYLE}
                data-workload-id={workload.id}
                data-workload-origin={workload.originatedFrom ?? ''}
                attributes={{
                    CardContent: { className: 'workload-card-content workload-compact' }
                }}
            >
                <button
                    type="button"
                    disabled={!execution}
                    className="block w-full text-left enabled:cursor-pointer"
                    aria-label={`View activity for ${workload.model} on ${target}`}
                    onClick={() =>
                        execution &&
                        openActivity({
                            node: execution,
                            engine,
                            model: attempt?.model ?? workload.model
                        })
                    }
                    title={`${workload.model} · ${EngineDisplayNames[engine]} · ${target} · ${formatDate(workload.createdAt)}`}
                >
                    <Flex align="center" justify="between" gap="2">
                        <Text kind="body/bold/sm" className="truncate min-w-0">
                            {workload.model}
                        </Text>
                        <Text
                            kind="body/semibold/sm"
                            style={{ color: waiting ? barColor : undefined }}
                        >
                            {waiting ? 'Queued' : 'Running'}
                        </Text>
                    </Flex>
                    <Flex align="center" justify="between" gap="2">
                        <Text kind="body/regular/sm" className="truncate min-w-0 text-subtle-color">
                            {detail?.application ?? 'Local PAIR'} · {EngineDisplayNames[engine]} ·{' '}
                            {target}
                        </Text>
                        <span className="whitespace-nowrap">
                            <Elapsed workload={workload} />
                        </span>
                    </Flex>
                </button>
            </Card>
        )
    }

    return (
        <Card
            className={className}
            density="compact"
            style={CARD_STYLE}
            data-workload-id={workload.id}
            data-workload-origin={workload.originatedFrom ?? ''}
            attributes={{ CardContent: { className: 'workload-card-content' } }}
        >
            <div className="workload-badge hidden" style={{ backgroundColor: barColor }}></div>
            <Stack gap="0" className="min-w-0">
                <Flex align="center" gap="2" className="min-w-0">
                    <EngineIcon type={engine} size={16} />
                    <Text kind="body/bold/sm" className="min-w-0 truncate">
                        {detail?.application
                            ? workload.model
                            : formatModelDisplayName(workload.model, engine)}
                    </Text>
                </Flex>

                {detail && (
                    <>
                        <Flex align="center" justify="between" gap="2">
                            <Text kind="body/semibold/sm" className="break-all">
                                {detail.application ?? 'Local PAIR'}
                            </Text>
                            <Elapsed workload={workload} />
                        </Flex>
                        <Text kind="body/regular/sm" className="break-all">
                            {EngineDisplayNames[engine]}
                            {attempt && attempt.model !== workload.model
                                ? ' · ' + attempt.model
                                : ''}
                            {detail.attempts.length > 1
                                ? ' · ' + detail.attempts.length + ' attempts'
                                : ''}
                        </Text>
                        {metrics && (
                            <Text kind="body/regular/sm" className="text-subtle-color">
                                {metrics}
                            </Text>
                        )}
                    </>
                )}
                {(requestedFromNodeText || executionNodeText) && (
                    <Stack gap="0" className="mt-1">
                        {requestedFromNodeText && (
                            <Flex align="center" wrap="wrap" gap="1">
                                <Text kind="body/regular/sm" className="text-subtle-color">
                                    {detail?.application ? 'Gateway' : 'Requested from'}
                                </Text>
                                <Text kind="body/regular/sm" className="text-subtle-color">
                                    {requestedFromNodeText}
                                </Text>
                            </Flex>
                        )}
                        {executionNodeText && (
                            <Flex align="center" wrap="wrap" gap="1">
                                <Text kind="body/regular/sm" className="text-subtle-color">
                                    {workloadNodeLabel(workload)}
                                </Text>
                                <Text kind="body/regular/sm" className="text-subtle-color">
                                    {executionNodeText}
                                </Text>
                            </Flex>
                        )}
                    </Stack>
                )}
                <Flex align="center" gap="2">
                    {subtext}
                    {execution && (
                        <Button
                            size="small"
                            kind="tertiary"
                            onClick={() =>
                                openActivity({
                                    node: execution,
                                    engine,
                                    model: attempt?.model ?? workload.model
                                })
                            }
                        >
                            Activity
                        </Button>
                    )}
                </Flex>
                {workload.error && workload.state === 'failed' && (
                    <Text
                        kind="body/regular/sm"
                        style={{ color: 'var(--text-color-feedback-danger)' }}
                    >
                        {workload.error}
                    </Text>
                )}
            </Stack>
        </Card>
    )
}

export default memo(WorkloadItemCard)
