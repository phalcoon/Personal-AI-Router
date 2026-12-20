<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 2 — Client Gateway administration

This phase adds the built-in listener and shared application credentials. Existing installations keep their current endpoints until an operator opts in. See [Phase 3](client-gateway-phase-3.md) for the unified catalog and current application permissions.

## Choose one primary

1. Upgrade the participating PAIR components together. Pair the nodes and verify their identities. Every trusted peer with PAIR engine settings access can administer the gateway, including issuing credentials. Only pair machines whose operators should have that privilege.
2. In **Settings → Client Gateway**, select the designated primary by its paired identity. For a headless primary, start `nvpair-tui` with `--gateway-authority self`. On each additional gateway, select the same primary or pass `--gateway-authority <paired-node-uuid>` at startup. Enrollment persists. A standalone installation can use `self`.
3. Confirm that the cluster policy shows **Connected**. Edits from other nodes go to the primary. If a save conflicts with a newer revision, PAIR reloads the settings and asks you to review the change. It never retries the write automatically. If synchronization fails, choose **Refresh** when the node is reachable again. Listener revisions are local to each node.

There is no automatic election. Do not initialize a second primary during an outage. Restore the original primary and its identity and policy together. A replacement identity, a different policy epoch or a revision older than the replica's saved copy requires operator intervention. Automatic authority transfer is outside this phase.

## Configure each listener

Open **Connection**, choose the gateway node and switch on **Enable gateway**. Enter a private or loopback listening IP, port and allowed network, then select **Save connection**. New listeners start disabled. Use a separate port from any active prototype. An unsuccessful bind or rejected certificate leaves the working listener in place.

The node selector applies only to **Connection**. **Application keys**, **Models & aliases**, **Engine priority** and **History** control the whole cluster.

Prefer HTTPS. For a generated certificate, copy the public certificate from the settings panel and install it in the application's trust store. Connect using the IP on the certificate. For custom TLS, put PEM files `custom.crt` and `custom.key` in the node's PAIR data directory under `lan-gateway`. Restrict the key to the service account and include the listening IP in the certificate's subject alternative names. Trust the issuing CA on each client. Check expiry in Settings and replace certificates before they expire.

HTTP and HTTPS both require a bearer key. HTTP sends the key and inference traffic in clear text. The listener exposes inference routes only. Administration uses PAIR's separate authenticated control connection.

## Migrate an application

1. Create a named application with access to all models or a list of specific model IDs. Save the one-time secret directly in the application's secret store. PAIR persists a verifier. If the secret is lost, rotate it and update the client.
2. Copy the endpoint and test model listing and a permitted inference request with the new key. Verify that a disallowed model is denied. Repeat for each client before retiring anything.
3. After a successful authenticated request, confirm **Retire prototype** on the relevant node. This stops the old listener, retires its configuration and removes the old key file. A successful test by one application cannot prove that all clients have migrated.

Disabling an application is reversible. Rotation preserves application identity and replaces the key. Revocation is permanent. Last-use data is metadata only. No chat content is needed for policy synchronization.

## Disconnection behavior

Replicas refresh every five seconds and receive revision invalidations from the primary. During loss of contact, a running replica can use its last authenticated snapshot for up to **60 seconds from the last successful sync**. A disconnected replica can still accept a recently revoked key within that window. Known invalidations suspend admission pending refresh. A replica that restarts has no grace until it synchronizes. Existing streams are not forcibly terminated by this admission rule.

The primary can continue serving its own policy. A replica cannot independently change application permissions while disconnected. Check freshness in Settings before assuming that a remote edit has taken effect.

## Verification scope

Automated coverage includes two paired broker instances with isolated proxy and engine-manager workers, key admission and revocation, listener rollback and restart, TLS validation, HTTP and HTTPS authorization, lease expiry and prototype retirement. The paired fixture checks admission against an unavailable engine. It does not test live inference. Windows listener behavior, client trust stores and an actual production cutover still need rollout checks.
