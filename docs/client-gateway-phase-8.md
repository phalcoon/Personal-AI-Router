<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 8 — Gateway rollout and recovery

## Upgrade without moving traffic

1. Save the installed service bundle, desktop build, launch settings, node identity, pairing data and engine configuration in an access-restricted backup outside source control. Verify hashes before stopping anything. Keep logs, Jobs and usage history out of the rollback bundle.
2. From `desktop`, run the appropriate build with `--stage`. This writes a fresh directory under `.private/release` and leaves the running binaries alone.

   ```sh
   npm run build:modular-binaries:linux:arm64 -- --stage
   npm run build:modular-binaries:linux:x64 -- --stage
   npm run build:modular-binaries:win:x64 -- --stage
   ```

3. Verify the manifest and all binaries after transfer. Drain requests and stop PAIR before swapping a complete bundle. On desktop, rebuild the renderer and main process from the same checkout and install the staged services in `desktop/cli-bin`. Reuse the existing executable paths. Restart the primary first, then one paired node at a time. Verify engine health and pairing after each restart.
4. Choose the always-on primary in **Settings → Client Gateway → Authority** on every node. A headless primary can enroll once with `nvpair-tui --gateway-authority self`. Check that every replica reports **Current** with the same revision. An incompatible peer needs an upgrade. Keep managed listeners disabled until ready for client testing.

## Connect applications

- Set **Engine priority** with Basalt first. PAIR schedules among eligible nodes within a priority level. Use the [model catalog](client-gateway-phase-3.md) to group equivalent engine IDs into a public alias. Include each eligible engine explicitly. Installed models appear on the next catalog request when discovery reports an eligible route.
- Select one gateway node, its private listening IP, a free port and an allowed client network. Keep the prototype on its own port. Prefer HTTPS. Trust the generated public certificate on each client and connect by the IP it covers. For custom TLS, install `lan-gateway/custom.crt` and `lan-gateway/custom.key` locally, restrict key access and trust the issuing CA. Check the IP subject alternative name and expiry. HTTP exposes the key and chat traffic to anyone who can observe the connection.
- Issue one key per application. Choose all visible models or grant selected public entries including any new aliases. Store the one-time secret directly in the client. Both protocols require `Authorization: Bearer <key>`. Disable temporarily, rotate to replace a lost credential while preserving attribution, or revoke permanently. Check synchronization before relying on a policy change.
- Set the client's OpenAI base URL to `https://<listening-ip>:<port>/v1`. List models, stream an allowed alias through `/chat/completions` and check a denied model. Enable the second gateway independently and repeat with only the base URL changed. Compare catalogs, Jobs attribution, the executing node in Activity and the two completed requests in Usage. Revoke the disposable test key and verify HTTP 401 on both nodes. Keep real clients on their existing endpoints until this succeeds.
- Migrate clients individually. Verify every application before [retiring the prototype](client-gateway-phase-2.md). Retirement removes its key. Direct engine connections bypass gateway attribution.

## Release evidence

The paired HTTPS test uses controlled inventory and a synthetic streaming backend. A pass covers alias listing, streaming, application and node attribution, synchronized request counts, credential revocation on both gateways and policy reload. It also checks Jobs for test content and key leakage. Live inventory checks query the engine directly. They do not establish production gateway discovery or a client cutover.

The two-gateway fixture passed with Basalt, ik-llama, LM Studio, llama.cpp,
vLLM and Ollama profiles. For each deployed engine, verify model discovery,
streaming and [Activity](client-gateway-phase-7.md) separately. Keep local
inventory and test logs outside the repository.

Run `TestGatewayRelease_StreamsOnBothGateways` in the broker suite with the matching proxy and engine manager. For an explicit live probe set `PAIR_TEST_CHAT_ENGINE` to the profile ID, `PAIR_TEST_CHAT_PORT` to a loopback port and `PAIR_TEST_CHAT_MODEL` to a loaded chat model, then run `TestGatewayRelease_LiveEngine`. This sends two short synthetic requests. The paired fixture supplies the model ID. Verify automatic listing separately by comparing the managed catalog to eligible inventory before and after an installation.

Check LAN ingress and certificate trust from a separate client. Confirm the
policy revision and Usage are synchronized on the desktop.

## Troubleshooting and recovery

- **401** — Check the application key and its status. **403** — Check scope, visibility, grouped native names and available routes. **503** — Check inventory, engine health and authority connectivity. A replica needs fresh policy after restart. After 60 seconds without synchronization it stops admitting new requests. Restore connectivity to the same primary.
- **Partial coverage** — Check the listed offline sources and UTC range. [Usage](client-gateway-phase-6.md) stores connection metadata and metrics only. Defaults are 90 days of request detail, 365 days of hourly summaries and daily summaries forever. Preview cluster retention changes before confirming. Shortening a window or turning a tier off can permanently remove records.
- **Failed listener change** — Verify the previous endpoint, port availability, network and certificate. Keep the previous working endpoint during investigation. Never disable certificate verification to make a probe pass.
- **Rollback** — Disable ingress and drain work. Preserve the latest authority identity, epoch, revision, verifiers, revocations and retention cutoffs. Restore only compatible binaries and necessary launch settings. Never restore obsolete policy, retired keys or history snapshots. If an older build cannot enforce current policy, keep ingress closed and recover with a compatible build. Verify revision, denied keys and history cutoffs before reopening. Never elect another primary to resolve a stale replica.
- **Recovery evidence** — The paired probe rejects the revoked key after reloading current policy. `TestRetentionPreviewDisableRestart` checks backup pruning, restart and rejection of expired records after retention is extended. A live binary downgrade was not performed.
