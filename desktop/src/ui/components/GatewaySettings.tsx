// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useRef, useState } from 'react'
import {
    Button,
    Dropdown,
    Flex,
    Stack,
    Switch,
    Tabs,
    Text,
    TextInput
} from '@nvidia/foundations-react-core'
import type { GatewayApplication, GatewayCommand, GatewayStatus } from '@/shared/types/gateway'
import { useConnectionStore } from '@/ui/stores/connection.store'
import { useNodesStore } from '@/ui/stores/nodes.store'
import { useClusterInvitationsStore } from '@/ui/stores/cluster-invitations.store'
import getErrorString from '@/shared/utils/get-error-string'
import { InlineErrorBanner } from './InlineErrorBanner'
import { GatewayCatalog } from './GatewayCatalog'
import { EngineDisplayNames, EngineManagerNames, EngineTypes } from '@/shared/constants/engines'
import { gatewayCatalog } from '@/shared/gateway-catalog'

type Run = (command: GatewayCommand) => Promise<boolean>

const sections = [
    { value: 'listener', children: 'Connection' },
    { value: 'keys', children: 'Application keys' },
    { value: 'catalog', children: 'Models & aliases' },
    { value: 'priority', children: 'Engine priority' },
    { value: 'history', children: 'History' }
]

function Copy({ value, label }: { value: string; label: string }) {
    const [feedback, setFeedback] = useState('')
    async function copy() {
        try {
            const native = window.windowApi?.window?.copyToClipboard
            if (native) await native(value)
            else await navigator.clipboard.writeText(value)
            setFeedback('Copied')
        } catch {
            setFeedback('Copy failed')
        }
    }
    return (
        <Button size="small" kind="secondary" onClick={() => void copy()}>
            {feedback || label}
        </Button>
    )
}

function ListenerForm({
    status,
    run,
    busy,
    target
}: {
    status: GatewayStatus
    run: Run
    busy: boolean
    target: string
}) {
    const saved = status.listener
    const split = saved.listen.lastIndexOf(':')
    const savedAddress = split < 0 ? '' : saved.listen.slice(0, split)
    const savedPort =
        split < 0 ? (status.legacy ? '18444' : '18443') : saved.listen.slice(split + 1)
    const [address, setAddress] = useState(savedAddress)
    const [port, setPort] = useState(savedPort)
    const [network, setNetwork] = useState(saved.network)
    const [enabled, setEnabled] = useState(saved.enabled)
    const [secure, setSecure] = useState(saved.protocol === 'https')
    const [custom, setCustom] = useState(saved.custom)
    const [retire, setRetire] = useState(false)
    const url = saved.protocol + '://' + saved.listen + '/v1'
    const dirty =
        enabled !== saved.enabled ||
        (enabled &&
            (address.trim() + ':' + port.trim() !== saved.listen ||
                network.trim() !== saved.network ||
                secure !== (saved.protocol === 'https') ||
                (secure && custom) !== saved.custom))
    return (
        <Stack gap="3" className="settings-card pair-paper p-4">
            <Flex align="center" justify="between">
                <Stack gap="1">
                    <Text kind="body/semibold/md">Enable gateway</Text>
                    <Text kind="body/regular/sm" className="text-subtle-color">
                        {status.online ? 'Online' : saved.enabled ? 'Unavailable' : 'Off'}
                        {dirty && ' · Unsaved changes'}
                    </Text>
                </Stack>
                <Switch
                    size="small"
                    disabled={busy}
                    checked={enabled}
                    onCheckedChange={setEnabled}
                    aria-label="Enable gateway"
                />
            </Flex>
            {status.online && (
                <Flex align="center" gap="2">
                    <code className="break-all">{url}</code>
                    <Copy key={url} value={url} label="Copy URL" />
                </Flex>
            )}
            {enabled && (
                <>
                    <div className="grid gap-3 sm:grid-cols-2">
                        <label>
                            Listen address
                            <TextInput
                                size="small"
                                aria-label="Listen address"
                                placeholder="Private IP"
                                value={address}
                                onValueChange={setAddress}
                            />
                        </label>
                        <label>
                            Port
                            <TextInput
                                size="small"
                                inputMode="numeric"
                                aria-label="Gateway port"
                                value={port}
                                onValueChange={setPort}
                            />
                        </label>
                        <label>
                            Allowed network
                            <TextInput
                                size="small"
                                aria-label="Allowed network"
                                placeholder="Subnet in CIDR notation"
                                value={network}
                                onValueChange={setNetwork}
                            />
                        </label>
                        <Flex align="center" justify="between">
                            <Text>Use HTTPS</Text>
                            <Switch
                                aria-label="Use HTTPS"
                                size="small"
                                checked={secure}
                                onCheckedChange={setSecure}
                            />
                        </Flex>
                    </div>
                    {secure ? (
                        <Stack gap="2">
                            <Flex justify="between" align="center">
                                <Text>Use a custom certificate</Text>
                                <Switch
                                    aria-label="Use a custom certificate"
                                    size="small"
                                    checked={custom}
                                    onCheckedChange={setCustom}
                                />
                            </Flex>
                            <Text kind="body/regular/sm" className="text-subtle-color">
                                {custom
                                    ? 'Put custom.crt and custom.key in the node’s PAIR data folder under lan-gateway. The certificate must cover the listening IP.'
                                    : 'PAIR generates a certificate for this IP. Trust the public certificate in your client before connecting.'}
                            </Text>
                            {status.certificate && (
                                <Flex align="center" gap="2">
                                    <Text>
                                        Expires {new Date(status.expires).toLocaleDateString()}
                                    </Text>
                                    <Copy
                                        key={status.expires}
                                        value={status.certificate}
                                        label="Copy public certificate"
                                    />
                                </Flex>
                            )}
                        </Stack>
                    ) : (
                        <InlineErrorBanner
                            severity="warning"
                            message="HTTP sends API keys and inference traffic unencrypted. Use only on a trusted network."
                        />
                    )}
                </>
            )}
            <Flex align="center" justify="between" gap="2">
                <Text kind="body/regular/sm" className="text-subtle-color">
                    An application key is always required.
                </Text>
                {dirty && (
                    <Button
                        size="small"
                        kind="secondary"
                        disabled={busy}
                        onClick={() => {
                            setEnabled(saved.enabled)
                            setAddress(savedAddress)
                            setPort(savedPort)
                            setNetwork(saved.network)
                            setSecure(saved.protocol === 'https')
                            setCustom(saved.custom)
                        }}
                    >
                        Cancel
                    </Button>
                )}
                <Button
                    size="small"
                    disabled={
                        busy ||
                        !dirty ||
                        (enabled &&
                            (!address.trim() ||
                                !network.trim() ||
                                !/^\d+$/.test(port.trim()) ||
                                Number(port) < 1 ||
                                Number(port) > 65535 ||
                                !status.fresh))
                    }
                    onClick={() =>
                        void run({
                            action: 'listener',
                            target,
                            revision: status.localRevision,
                            listener: {
                                enabled,
                                listen: address ? address.trim() + ':' + port.trim() : '',
                                network: network.trim(),
                                protocol: secure ? 'https' : 'http',
                                custom: secure && custom
                            }
                        })
                    }
                >
                    Save connection
                </Button>
            </Flex>
            {status.legacy && (
                <InlineErrorBanner
                    severity="warning"
                    message={
                        retire
                            ? 'This stops the prototype and deletes its old keys. Existing clients using those keys will disconnect.'
                            : 'The original gateway is still active. Choose a different port, create named keys and verify the new connection before retiring it.'
                    }
                >
                    <Button
                        size="small"
                        disabled={busy || !status.online}
                        onClick={() => {
                            if (!retire) setRetire(true)
                            else
                                void run({
                                    action: 'retire',
                                    target,
                                    revision: status.localRevision
                                })
                        }}
                    >
                        {retire ? 'Confirm retirement' : 'Retire prototype'}
                    </Button>
                    {retire && (
                        <Button kind="secondary" size="small" onClick={() => setRetire(false)}>
                            Cancel
                        </Button>
                    )}
                </InlineErrorBanner>
            )}
        </Stack>
    )
}

function RetentionSettings({
    status,
    run,
    busy
}: {
    status: GatewayStatus
    run: Run
    busy: boolean
}) {
    const { authority, epoch, revision, retention } = status.policy
    const [draft, setDraft] = useState(retention)
    const [reviewed, setReviewed] = useState(false)
    const tiers = ['detail', 'hourly', 'daily'] as const
    const labels = {
        detail: 'Jobs and request detail',
        hourly: 'Hourly summaries',
        daily: 'Daily summaries'
    }
    const valid = tiers.every(
        k => Number.isInteger(draft[k]) && draft[k] >= -1 && draft[k] <= 36500
    )
    const changed = tiers.some(k => draft[k] !== retention[k])
    const base = { authority, epoch, revision, retention: draft }
    const counts = reviewed && status.preview
    return (
        <Stack gap="3" className="settings-card pair-paper p-4">
            <Text kind="body/semibold/md">Cluster history</Text>
            <Text kind="body/regular/sm">
                Set each retention period independently. PAIR keeps connection metadata and metrics
                only. Turning a tier off deletes its history across paired nodes.
            </Text>
            {tiers.map(k => {
                const days = draft[k]
                function change(value: number) {
                    setReviewed(false)
                    setDraft({ ...draft, [k]: value })
                }
                return (
                    <Flex key={k} align="center" justify="between" gap="2">
                        <Text>{labels[k]}</Text>
                        <Flex align="center" gap="2">
                            {days !== 0 && days !== -1 && (
                                <div className="w-24">
                                    <TextInput
                                        size="small"
                                        aria-label={labels[k] + ' in days'}
                                        inputMode="numeric"
                                        disabled={busy}
                                        value={Number.isNaN(days) ? '' : String(days)}
                                        onValueChange={v => {
                                            if (/^\d{0,5}$/.test(v)) change(Number(v) || NaN)
                                        }}
                                    />
                                </div>
                            )}
                            <Dropdown
                                size="small"
                                aria-label={labels[k]}
                                disabled={busy}
                                items={[
                                    {
                                        children: 'Days',
                                        onSelect: () => change(retention[k] > 0 ? retention[k] : 90)
                                    },
                                    { children: 'Forever', onSelect: () => change(-1) },
                                    { children: 'Off', onSelect: () => change(0) }
                                ]}
                            >
                                {days === 0 ? 'Off' : days === -1 ? 'Forever' : 'Days'}
                            </Dropdown>
                        </Flex>
                    </Flex>
                )
            })}
            {!valid && <Text>Enter a whole number from 1 to 36,500 days.</Text>}
            {counts && (
                <Text kind="body/regular/sm">
                    This node would remove {counts.detail} Jobs, {counts.hourly} hourly records and{' '}
                    {counts.daily} daily records. Other nodes may have additional history. Deletions
                    are permanent and apply when each node synchronizes.
                </Text>
            )}
            <Flex gap="2">
                {counts ? (
                    <>
                        <Button
                            size="small"
                            disabled={busy}
                            onClick={() =>
                                void run({ ...base, action: 'retention', confirmed: true })
                            }
                        >
                            Confirm cluster change
                        </Button>
                        <Button size="small" kind="tertiary" onClick={() => setReviewed(false)}>
                            Cancel
                        </Button>
                    </>
                ) : (
                    <Button
                        size="small"
                        disabled={!changed || !valid || busy}
                        onClick={async () =>
                            setReviewed(await run({ ...base, action: 'previewRetention' }))
                        }
                    >
                        Preview changes
                    </Button>
                )}
            </Flex>
        </Stack>
    )
}

function EnginePriority({ status, run, busy }: { status: GatewayStatus; run: Run; busy: boolean }) {
    const { authority, epoch, revision, engineOrder } = status.policy
    const [order, setOrder] = useState(engineOrder)
    const changed = order.some((engine, index) => engine !== engineOrder[index])
    function move(index: number, step: number) {
        const next = [...order]
        next.splice(index + step, 0, ...next.splice(index, 1))
        setOrder(next)
    }
    return (
        <Stack gap="3" className="settings-card pair-paper p-4">
            <Text kind="body/semibold/md">Engine priority</Text>
            <Text kind="body/regular/sm">
                All gateways try engines in this order. PAIR balances requests across nodes within
                each engine before trying the next one.
            </Text>
            {order.map((engine, index) => {
                const type = EngineTypes.find(t => EngineManagerNames[t] === engine)
                const label = type ? EngineDisplayNames[type] : engine
                return (
                    <Flex key={engine} align="center" justify="between" gap="2">
                        <Text>
                            {index + 1}. {label}
                        </Text>
                        <Flex gap="2">
                            <Button
                                size="small"
                                kind="secondary"
                                disabled={busy || index === 0}
                                aria-label={'Move ' + label + ' up'}
                                onClick={() => move(index, -1)}
                            >
                                Up
                            </Button>
                            <Button
                                size="small"
                                kind="secondary"
                                disabled={busy || index === order.length - 1}
                                aria-label={'Move ' + label + ' down'}
                                onClick={() => move(index, 1)}
                            >
                                Down
                            </Button>
                        </Flex>
                    </Flex>
                )
            })}
            <Flex gap="2">
                <Button
                    size="small"
                    disabled={!changed || busy || !status.fresh}
                    onClick={() =>
                        void run({
                            action: 'priority',
                            authority,
                            epoch,
                            revision,
                            engineOrder: order
                        })
                    }
                >
                    Save priority
                </Button>
                {changed && (
                    <Button
                        size="small"
                        kind="secondary"
                        disabled={busy}
                        onClick={() => setOrder(engineOrder)}
                    >
                        Cancel
                    </Button>
                )}
            </Flex>
        </Stack>
    )
}

function Applications({ status, run, busy }: { status: GatewayStatus; run: Run; busy: boolean }) {
    const { policy } = status
    const [name, setName] = useState('')
    const [editing, setEditing] = useState('')
    const form = useRef<HTMLDivElement>(null)
    const [selected, setSelected] = useState(false)
    const [models, setModels] = useState<string[]>([])
    const { visible, names } = gatewayCatalog(status)
    const options = new Set([...visible.keys(), ...models])
    const [confirm, setConfirm] = useState<GatewayCommand>()
    const base = { authority: policy.authority, epoch: policy.epoch, revision: policy.revision }
    function edit(app?: GatewayApplication) {
        if (app) form.current?.scrollIntoView?.({ block: 'nearest' })
        setName(app?.name ?? '')
        setEditing(app?.id ?? '')
        setSelected(app?.scope === 'selected')
        setModels(app?.models ?? [])
        setConfirm(undefined)
    }
    async function save() {
        if (
            await run({
                ...base,
                action: editing ? 'edit' : 'create',
                name,
                id: editing,
                scope: selected ? 'selected' : 'all',
                models: selected ? models : []
            })
        )
            edit()
    }
    return (
        <Stack gap="3" className="settings-card pair-paper p-4">
            <Text kind="body/semibold/md">Application keys</Text>
            <Text kind="body/regular/sm" className="text-subtle-color">
                Keys apply across gateways. Rotating a key keeps the application’s identity and
                invalidates its previous key.
            </Text>
            {policy.apps.map(app => (
                <Stack gap="2" key={app.id} className="border-b border-base pb-3">
                    <Flex align="center" justify="between" gap="2">
                        <Text kind="body/semibold/md">{app.name}</Text>
                        <Text>{app.state}</Text>
                    </Flex>
                    <Text kind="body/regular/sm" className="break-all">
                        {app.scope === 'all'
                            ? 'All visible models'
                            : app.models.map(id => names.get(id) ?? id).join(', ') ||
                              'No models'}{' '}
                        ·{' '}
                        {app.lastUsed
                            ? 'Last used ' + new Date(app.lastUsed).toLocaleString()
                            : 'Never used'}
                    </Text>
                    {app.state !== 'revoked' && (
                        <div className="flex flex-wrap gap-2">
                            <Button
                                kind="secondary"
                                size="small"
                                disabled={busy}
                                onClick={() => edit(app)}
                            >
                                Edit
                            </Button>
                            <Button
                                kind="secondary"
                                size="small"
                                disabled={busy}
                                onClick={() =>
                                    void run({
                                        ...base,
                                        action: app.state === 'enabled' ? 'disable' : 'enable',
                                        id: app.id
                                    })
                                }
                            >
                                {app.state === 'enabled' ? 'Disable' : 'Enable'}
                            </Button>
                            <Button
                                kind="secondary"
                                size="small"
                                disabled={busy}
                                onClick={() =>
                                    setConfirm({ ...base, action: 'rotate', id: app.id })
                                }
                            >
                                Rotate
                            </Button>
                            <Button
                                kind="secondary"
                                size="small"
                                disabled={busy}
                                onClick={() =>
                                    setConfirm({ ...base, action: 'revoke', id: app.id })
                                }
                            >
                                Revoke
                            </Button>
                        </div>
                    )}
                    {confirm && confirm.id === app.id && confirm.revision === policy.revision && (
                        <InlineErrorBanner
                            severity="warning"
                            message={
                                confirm.action === 'rotate'
                                    ? 'Replace this key now? The old key will stop working.'
                                    : 'Permanently revoke this key?'
                            }
                        >
                            <Button
                                disabled={busy}
                                size="small"
                                onClick={() => {
                                    void run(confirm)
                                    setConfirm(undefined)
                                }}
                            >
                                Confirm
                            </Button>
                            <Button
                                size="small"
                                kind="secondary"
                                onClick={() => setConfirm(undefined)}
                            >
                                Cancel
                            </Button>
                        </InlineErrorBanner>
                    )}
                </Stack>
            ))}
            <div ref={form}>
                <Text kind="body/semibold/md">
                    {editing ? 'Edit application access' : 'New application key'}
                </Text>
            </div>
            <TextInput
                size="small"
                aria-label="Application name"
                placeholder="Application name"
                value={name}
                onValueChange={setName}
            />
            <Flex justify="between">
                <Text>Limit to selected models</Text>
                <Switch
                    size="small"
                    aria-label="Limit to selected models"
                    checked={selected}
                    onCheckedChange={setSelected}
                />
            </Flex>
            {selected && (
                <Stack gap="2" className="max-h-64 overflow-y-auto">
                    {!models.length && (
                        <Text>No models selected. This key will have no access.</Text>
                    )}
                    {[...options].map(id => (
                        <Flex key={id} align="center" justify="between" gap="2">
                            <Text className="break-all">
                                {names.get(id) ?? id} {visible.has(id) ? '' : '· Unavailable'}
                            </Text>
                            <Switch
                                size="small"
                                aria-label={'Allow ' + (names.get(id) ?? id)}
                                checked={models.includes(id)}
                                onCheckedChange={checked =>
                                    setModels(
                                        checked ? [...models, id] : models.filter(m => m !== id)
                                    )
                                }
                            />
                        </Flex>
                    ))}
                </Stack>
            )}
            <Flex gap="2">
                <Button
                    size="small"
                    disabled={busy || !name.trim() || !status.fresh}
                    onClick={() => void save()}
                >
                    {editing ? 'Save access' : 'Create key'}
                </Button>
                {editing && (
                    <Button kind="secondary" size="small" onClick={() => edit()}>
                        Cancel
                    </Button>
                )}
            </Flex>
        </Stack>
    )
}

export default function GatewaySettings() {
    const self = useConnectionStore(s => s.selfId) ?? ''
    const selfName = useNodesStore(s => s.nodes.get(self)?.name)
    const members = useClusterInvitationsStore(s => s.members)
    const nodes = [
        { id: self, name: selfName ? selfName + ' (this node)' : 'This node' },
        ...members
            .filter(n => n.nodeUuid !== self && n.state === 'member')
            .map(n => ({ id: n.nodeUuid, name: n.name }))
    ]
    const [authority, setAuthority] = useState('')
    const [target, setTarget] = useState('')
    const [section, setSection] = useState('listener')
    const pending = useRef(false)
    const notice = useRef<HTMLDivElement>(null)
    const [local, setLocal] = useState<GatewayStatus>()
    const [remote, setRemote] = useState<GatewayStatus>()
    const [busy, setBusy] = useState(false)
    const [secret, setSecret] = useState('')
    const [error, setError] = useState('')
    const [feedback, setFeedback] = useState('')
    const selected = target && target !== self ? remote : local
    const owner = local?.policy.authority
    const label = (id: string) => nodes.find(n => n.id === id)?.name ?? id
    const run = useCallback(
        async (command: GatewayCommand) => {
            if (pending.current) return false
            pending.current = true
            setBusy(true)
            setError('')
            setFeedback('')
            const remoteTarget = command.target && command.target !== self
            const store = remoteTarget ? setRemote : setLocal
            try {
                const result = await window.pairApi.gateway(command)
                const { secret: issued, ...rest } = result
                if (issued) setSecret(issued)
                store({ ...rest, secret: '' })
                if (
                    !issued &&
                    command.action !== 'status' &&
                    command.action !== 'previewRetention'
                ) {
                    setFeedback(
                        command.action === 'listener' ? 'Connection saved.' : 'Settings saved.'
                    )
                }
                return true
            } catch (e) {
                const message = getErrorString(e)
                const listener = command.action === 'listener' || command.action === 'retire'
                const conflict =
                    /policy changed, refresh|listener settings changed|refresh settings before previewing retention/i.test(
                        message
                    )
                if (conflict && command.revision !== undefined) {
                    try {
                        // Re-sync the existing replica immediately. A status read alone can
                        // still return the cached revision until the next broker sync.
                        const latest = await window.pairApi.gateway(
                            listener
                                ? { action: 'status', target: command.target }
                                : { action: 'connect', authority: command.authority }
                        )
                        store({ ...latest, secret: '' })
                        setError(
                            'Settings changed on another node. The latest settings are loaded. Review your change and save again.'
                        )
                    } catch {
                        setError(
                            'Settings changed and could not be refreshed. Check the connection and select Refresh before saving again.'
                        )
                    }
                } else {
                    setError(
                        message
                            .replace(/^.*?remote \/v1\/engine-settings\/gateway: HTTP \d+:\s*/i, '')
                            .replace(/^-32000:\s*/, '')
                    )
                }
                return false
            } finally {
                pending.current = false
                setBusy(false)
            }
        },
        [self]
    )
    useEffect(() => {
        void run({ action: 'status' })
    }, [run])
    useEffect(() => {
        if (error || secret || feedback) notice.current?.scrollIntoView?.({ block: 'nearest' })
    }, [error, secret, feedback])
    return (
        <Stack gap="3" className="p-4 w-full min-w-0 shrink-0 gateway-settings">
            <Flex align="center" justify="between">
                <Text kind="body/bold/md">Client Gateway</Text>
                <Button
                    size="small"
                    kind="secondary"
                    disabled={busy}
                    onClick={async () => {
                        const ok = await run({ action: 'status' })
                        if (ok && section === 'listener' && target && target !== self)
                            await run({ action: 'status', target })
                    }}
                >
                    Refresh
                </Button>
            </Flex>
            {(error || secret || feedback) && (
                <div ref={notice}>
                    {error && <InlineErrorBanner message={error} onClose={() => setError('')} />}
                    {feedback && (
                        <InlineErrorBanner
                            severity="info"
                            message={feedback}
                            onClose={() => setFeedback('')}
                        />
                    )}
                    {secret && (
                        <Stack gap="2" className="settings-card pair-paper p-4" role="status">
                            <Text kind="body/semibold/md">
                                Save this key now. It is shown only once.
                            </Text>
                            <code className="break-all select-all">{secret}</code>
                            <Flex gap="2">
                                <Copy value={secret} label="Copy key" />
                                <Button size="small" onClick={() => setSecret('')}>
                                    Done
                                </Button>
                            </Flex>
                        </Stack>
                    )}
                </div>
            )}
            {busy && !local && <Text role="status">Loading gateway settings…</Text>}
            {local && !owner && (
                <Stack gap="3" className="settings-card pair-paper p-4">
                    <Text kind="body/semibold/md">Choose the configuration authority</Text>
                    <Text>
                        Choose the same always-on node on each installation. This creates the policy
                        there if needed. Gateways require a fresh connection after restart and stop
                        accepting new requests after 60 seconds offline.
                    </Text>
                    <Dropdown
                        size="small"
                        aria-label="Authority"
                        items={nodes.map(n => ({
                            children: n.name,
                            onSelect: () => setAuthority(n.id)
                        }))}
                    >
                        {authority ? label(authority) : 'Choose a node'}
                    </Dropdown>
                    <Button
                        size="small"
                        disabled={!authority || busy}
                        onClick={() => void run({ action: 'connect', authority })}
                    >
                        Use this authority
                    </Button>
                </Stack>
            )}
            {local && owner && (
                <>
                    <Text kind="body/regular/sm" className="text-subtle-color">
                        Cluster policy · {label(owner)} · Revision {local.policy.revision} ·{' '}
                        {local.fresh ? 'Connected' : 'Sync expired'}
                    </Text>
                    {local.problem && (
                        <InlineErrorBanner severity="warning" message={local.problem} />
                    )}
                    <div className="min-w-0 overflow-x-auto">
                        <Tabs
                            value={section}
                            items={sections}
                            className="no-px-tabs-content w-max min-w-full"
                            onValueChange={value => {
                                setSection(String(value))
                                setFeedback('')
                            }}
                        />
                    </div>
                    <div hidden={section !== 'listener'}>
                        <Flex align="center" justify="between" wrap="wrap" gap="2" className="mb-3">
                            <Stack gap="1">
                                <Text kind="body/semibold/md">Gateway node</Text>
                                <Text kind="body/regular/sm" className="text-subtle-color">
                                    Choose where clients connect. The other tabs apply across the
                                    cluster.
                                </Text>
                            </Stack>
                            <Dropdown
                                size="small"
                                aria-label="Gateway node"
                                disabled={busy}
                                items={nodes.map(n => ({
                                    children: n.name,
                                    onSelect: () => {
                                        setTarget(n.id)
                                        setRemote(undefined)
                                        void run({ action: 'status', target: n.id })
                                    }
                                }))}
                            >
                                {label(target || self)}
                            </Dropdown>
                        </Flex>
                        {!selected && busy && <Text role="status">Loading connection…</Text>}
                        {selected && selected !== local && selected.problem && (
                            <InlineErrorBanner severity="warning" message={selected.problem} />
                        )}
                        {selected &&
                            (selected.policy.authority === owner ? (
                                <ListenerForm
                                    key={(target || self) + '-' + selected.localRevision}
                                    status={selected}
                                    run={run}
                                    busy={busy}
                                    target={target}
                                />
                            ) : (
                                <InlineErrorBanner message="This node must first connect to the same policy authority in its local settings." />
                            ))}
                    </div>
                    <div hidden={section !== 'history'}>
                        <RetentionSettings
                            key={'history-' + local.policy.revision}
                            status={local}
                            run={run}
                            busy={busy || !!secret}
                        />
                    </div>
                    <div hidden={section !== 'priority'}>
                        <EnginePriority
                            key={JSON.stringify(local.policy.engineOrder)}
                            status={local}
                            run={run}
                            busy={busy || !!secret}
                        />
                    </div>
                    <div hidden={section !== 'catalog'}>
                        <GatewayCatalog
                            key={JSON.stringify(local.policy.aliases)}
                            status={local}
                            run={run}
                            busy={busy || !!secret}
                        />
                    </div>
                    <div hidden={section !== 'keys'}>
                        <Applications
                            key={JSON.stringify(
                                local.policy.apps.map(a => [
                                    a.id,
                                    a.keyId,
                                    a.name,
                                    a.state,
                                    a.scope,
                                    a.models
                                ])
                            )}
                            status={local}
                            run={run}
                            busy={busy || !!secret}
                        />
                    </div>
                </>
            )}
        </Stack>
    )
}
