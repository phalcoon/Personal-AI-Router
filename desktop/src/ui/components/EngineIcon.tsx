// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { CSSProperties } from 'react'
import { type EngineType } from '@/shared/types/engines'
import { EngineDisplayNames } from '@/shared/constants/engines'
import ollamaIcon from '@/ui/assets/engine-icons/ollama.png?inline'
import lmStudioIcon from '@/ui/assets/engine-icons/lm-studio.png?inline'
import llamaCppIcon from '@/ui/assets/engine-icons/llama-cpp.svg?inline'
import vllmIcon from '@/ui/assets/engine-icons/vllm.svg?inline'

const engineIcons: Partial<Record<EngineType, string>> = {
    ollama: ollamaIcon,
    'lm-studio': lmStudioIcon,
    'llama-cpp': llamaCppIcon,
    vllm: vllmIcon
}

export default function EngineIcon({ type, size = 32 }: { type: EngineType; size?: number }) {
    if (!Object.hasOwn(engineIcons, type))
        return (
            <span
                className="inline-flex items-center justify-center rounded bg-surface-sunken"
                style={{ width: size, height: size }}
                aria-label={EngineDisplayNames[type]}
            >
                {type === 'basalt' ? 'B' : 'ik'}
            </span>
        )
    const icon = engineIcons[type]

    const dimension = `${size}px`
    const imgStyle: CSSProperties = {
        width: '100%',
        height: '100%',
        objectFit: type === 'lm-studio' ? 'cover' : 'contain'
    }
    const containerStyle: CSSProperties = {
        width: dimension,
        minWidth: dimension,
        maxWidth: dimension,
        height: dimension,
        minHeight: dimension,
        maxHeight: dimension,
        backgroundColor: '#fff',
        borderRadius: '25%',
        overflow: 'hidden'
    }

    return (
        <div style={containerStyle}>
            <img src={icon} alt={EngineDisplayNames[type]} style={imgStyle} />
        </div>
    )
}
