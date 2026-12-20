// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react'
import { Button, Flex, Stack, Switch, Text, TextInput } from '@nvidia/foundations-react-core'
import type {
    GatewayAlias,
    GatewayCommand,
    GatewayMember,
    GatewayStatus
} from '@/shared/types/gateway'
import { gatewayCatalog, memberKey } from '@/shared/gateway-catalog'

export function GatewayCatalog({
    status,
    run,
    busy
}: {
    status: GatewayStatus
    run: (c: GatewayCommand) => Promise<boolean>
    busy: boolean
}) {
    const { policy, inventory } = status
    const { members, owners, assigned, names, installed, visible, native } = gatewayCatalog(status)
    const [draft, setDraft] = useState<GatewayAlias>()
    const [remove, setRemove] = useState('')
    const [query, setQuery] = useState('')
    const base = { authority: policy.authority, epoch: policy.epoch, revision: policy.revision }
    const disabled = busy || !status.fresh
    const name = draft?.name.trim() ?? ''
    const conflictsWithNative = (label: string, selected: GatewayMember[]) =>
        installed.has(label) &&
        inventory.some(
            source =>
                source.models?.includes(label) &&
                !selected.some(m => m.engine === source.engine && m.model === label)
        )
    const conflict =
        conflictsWithNative(name, draft?.members ?? []) ||
        policy.aliases.some(a => a.name === name && a.id !== draft?.id)
    const missing = inventory.filter(s => s.models === null).length
    function toggle(m: GatewayMember, checked: boolean) {
        if (!draft) return
        setDraft({
            ...draft,
            members: checked
                ? [...draft.members, m]
                : draft.members.filter(x => memberKey(x) !== memberKey(m))
        })
    }
    function visibility(id: string) {
        return (
            <Switch
                size="small"
                aria-label={'Show ' + (names.get(id) ?? id)}
                checked={!policy.hidden.includes(id)}
                disabled={disabled || !!draft}
                onCheckedChange={checked =>
                    void run({ ...base, action: checked ? 'show' : 'hide', id })
                }
            />
        )
    }
    return (
        <Stack gap="3" className="settings-card pair-paper p-4">
            <Flex justify="between" align="center">
                <Text kind="body/semibold/md">Model catalog · {visible.size} visible</Text>
                <Button
                    size="small"
                    kind="secondary"
                    disabled={disabled || !!draft}
                    onClick={() => {
                        setRemove('')
                        setDraft({ id: '', name: '', members: [] })
                    }}
                >
                    New alias
                </Button>
            </Flex>
            <Text kind="body/regular/sm">
                Changes apply to every gateway. Grouped models are available under their alias.
                Hiding a native ID also removes it from every alias until you show it again.
            </Text>
            {(!inventory.length || missing > 0) && (
                <Text>
                    {inventory.length
                        ? missing + ' engine inventories unavailable.'
                        : 'Waiting for engine inventory.'}{' '}
                    Refresh to check again.
                </Text>
            )}
            {policy.aliases.map(a => (
                <Stack key={a.id} gap="1">
                    <Flex align="center" justify="between" gap="2">
                        <Text className="break-all">
                            {a.name} ·{' '}
                            {visible.has(a.id)
                                ? 'Available'
                                : policy.hidden.includes(a.id)
                                  ? 'Hidden'
                                  : 'Unavailable'}
                        </Text>
                        <Flex gap="2" align="center">
                            <Button
                                size="small"
                                kind="secondary"
                                disabled={disabled || !!draft}
                                onClick={() => {
                                    setRemove('')
                                    setDraft(a)
                                }}
                            >
                                Edit
                            </Button>
                            <Button
                                size="small"
                                kind="secondary"
                                disabled={disabled || !!draft}
                                onClick={() => setRemove(a.id)}
                            >
                                Delete
                            </Button>
                            {visibility(a.id)}
                        </Flex>
                    </Flex>
                    <Text className="break-all" kind="body/regular/sm">
                        {a.members
                            .map(
                                m =>
                                    m.engine +
                                    ' / ' +
                                    m.model +
                                    (owners.has(memberKey(m)) ? '' : ' (offline)')
                            )
                            .join(' · ')}
                    </Text>
                    {conflictsWithNative(a.name, a.members) && (
                        <Text>
                            New native ID conflicts with this alias. Rename the alias to expose that
                            ID.
                        </Text>
                    )}
                    {remove === a.id && (
                        <Stack gap="2">
                            <Text>
                                Delete this alias and its grants? Visible members will return under
                                native IDs.
                            </Text>
                            <Flex gap="2">
                                <Button
                                    size="small"
                                    disabled={disabled}
                                    onClick={() =>
                                        void run({ ...base, action: 'deleteAlias', id: a.id })
                                    }
                                >
                                    Confirm deletion
                                </Button>
                                <Button size="small" kind="secondary" onClick={() => setRemove('')}>
                                    Cancel
                                </Button>
                            </Flex>
                        </Stack>
                    )}
                </Stack>
            ))}
            {draft ? (
                <Stack gap="2">
                    <TextInput
                        size="small"
                        aria-label="Alias name"
                        placeholder="Public model name"
                        value={draft.name}
                        onValueChange={value => setDraft({ ...draft, name: value })}
                    />
                    {conflict && <Text>This name is already in use.</Text>}
                    <Text>Choose the models this alias can use on any node.</Text>
                    <Stack gap="2" className="max-h-64 overflow-y-auto">
                        {[...members].map(([key, m]) => {
                            const owner = assigned.get(key)
                            return (
                                <Flex key={key} align="center" justify="between" gap="2">
                                    <Text className="break-all">
                                        {m.engine} / {m.model} · {owners.get(key)?.size ?? 0} nodes{' '}
                                        {owner && owner !== draft.id
                                            ? '· In ' + names.get(owner)
                                            : ''}
                                    </Text>
                                    <Switch
                                        size="small"
                                        aria-label={m.engine + ' / ' + m.model}
                                        disabled={disabled || (!!owner && owner !== draft.id)}
                                        checked={draft.members.some(x => memberKey(x) === key)}
                                        onCheckedChange={checked => toggle(m, checked)}
                                    />
                                </Flex>
                            )
                        })}
                    </Stack>
                    <Flex gap="2">
                        <Button
                            size="small"
                            disabled={disabled || !name || !draft.members.length || conflict}
                            onClick={() => void run({ ...base, ...draft, name, action: 'alias' })}
                        >
                            Save alias
                        </Button>
                        <Button size="small" kind="secondary" onClick={() => setDraft(undefined)}>
                            Cancel
                        </Button>
                    </Flex>
                </Stack>
            ) : (
                <>
                    <Text kind="body/semibold/md">Native model visibility</Text>
                    {native.length > 8 && (
                        <TextInput
                            size="small"
                            aria-label="Filter model IDs"
                            placeholder="Filter models"
                            value={query}
                            onValueChange={setQuery}
                        />
                    )}
                    <Stack gap="2" className="max-h-64 overflow-y-auto">
                        {native
                            .filter(id => id.toLowerCase().includes(query.toLowerCase()))
                            .map(id => (
                                <Flex key={id} align="center" justify="between" gap="2">
                                    <Text className="break-all">
                                        {id} {!installed.has(id) ? '· Offline' : ''}
                                    </Text>
                                    {visibility(id)}
                                </Flex>
                            ))}
                    </Stack>
                </>
            )}
        </Stack>
    )
}
