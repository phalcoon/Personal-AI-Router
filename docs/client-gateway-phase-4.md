<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 4 — Engine priority, scheduling and inference

## Configure priority

Open **Settings → Client Gateway → Engine priority** on an enrolled node. Move engines up or down and choose **Save priority**. The primary checks the policy revision and distributes the updated order. If a concurrent edit wins, refresh before reapplying the change.

The default order is Basalt, ik-llama, LM Studio, llama.cpp, vLLM, then Ollama. All six entries must appear exactly once. Policy version 3 adds the order. The broker supplies the default when reading a local v1 or v2 policy. Upgrade participating components together. A peer that cannot validate the new policy must not serve as an active gateway.

## How PAIR picks an owner

1. Authenticate the application and resolve the requested public name through the [authorized catalog](client-gateway-phase-3.md). An alias can only route to members admitted for that request.
2. Visit engines in the saved order. Skip missing facades, unsupported routes, unreachable nodes and owners without the exact native ID. A local load-on-request engine can be eligible while idle.
3. Pass the eligible owners of the first matching engine to PAIR's node scheduler. Existing node selection, pressure, cooldown and reservations apply within that engine. A lower-ranked engine being idle does not override the configured order.
4. Translate the public name to the selected native ID for this attempt. For multiple matching members on one node, use native IDs in lexical order. Keep other request fields intact, including nested tool schemas, image input, reasoning settings and numeric values.

A request uses the existing five-dispatch budget across all engines. On a retryable failure, release the reservation and recheck discovery before the next dispatch. Each engine, node and native ID combination is attempted at most once. A changed policy revision, revoked credential, expired lease or lost authority pin stops further managed attempts. No retry starts after the job deadline. The existing transport permits a cold load to continue while waiting for upstream headers.

Retryable outcomes include transport failures before commitment, a stale-owner 404, HTTP 408, 429 and 5xx. Client validation and authentication failures return directly. A committed response stays on its serving owner. If either side disconnects mid-stream, PAIR ends that request without replaying its output.

## Response and Jobs behavior

For an alias, PAIR restores the public model name in JSON and server-sent event model fields, including Responses and Messages envelopes. Each SSE event is forwarded independently. Aliased JSON bodies and individual SSE events have a 64 MiB translation limit. Request and response content is transient.

The existing workload key includes the initial engine, so all retries keep that engine identity and one request ID. The scheduled node follows each placement. See [Phase 5 Jobs](client-gateway-phase-5.md) for the execution engine, application and individual attempts.

## Verification scope

The tests use isolated proxy workers, a paired policy relay and synthetic backends. They exercise all six configured engine profiles for chat, completions, embeddings, Responses, Messages and token counting, including rejection where a profile lacks the route. They check the proxy protocol and request preservation. PAIR inventory does not specify per-model support for tools, vision or reasoning. A deployed model can still reject an unsupported option.

Live ik-llama inference, real model feature checks and Windows listener testing remain rollout checks. No active endpoint must be changed to run the isolated tests.
