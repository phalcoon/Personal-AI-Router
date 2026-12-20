<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 7 — Live activity

**Overview** shows a compact map for the busiest reported engine on each visible
node. Select its button or **Activity** on a scheduled Job to focus on the
executing node, engine and native model. **Activity → All nodes** returns to
the cluster. Use **Full screen** to monitor the dashboard and Escape to leave.
The view follows live work. It cannot replay a past request's routing map.

## Running and waiting

Overview shows running and queued totals in Jobs. Solid blue connections carry
moving dots. Dashed teal connections pulse in place while a request waits.
With five or more active requests, select a compact card to open Activity.

Basalt can acknowledge HTTP streams before a slot is available. Its node
monitor reports busy slots and queue depth directly, including any work
outside PAIR. Basalt does not associate these counters with PAIR IDs.
Overview estimates which individual streams are waiting by arrival order.
When counts differ, it only marks overflow beyond the reported slot capacity
as waiting, in addition to requests already queued by PAIR. If the sample
expires, Jobs returns to the proxy state. This display leaves routing,
recorded timestamps and usage unchanged.

## Capabilities

| Engine | Map | Rates | Concurrency |
| --- | --- | --- | --- |
| Basalt, routed experts | 36 × 16 measured routing groups | Live decode and reported mean prefill | Active and total slots |
| Basalt, dense weights | Reported placement by tier | Same when present | Same when present |
| Basalt without a usable map | Inference | Reported rates when available | Slots or PAIR Jobs |
| ik-llama | Inference | Last measured PAIR output speed when available | Running PAIR Jobs |
| llama.cpp | Inference | Last measured PAIR output speed when available | Running PAIR Jobs |
| LM Studio | Inference | Last measured PAIR output speed when available | Running PAIR Jobs |
| Ollama | Inference | Last measured PAIR output speed when available | Running PAIR Jobs |
| vLLM | Inference | Last measured PAIR output speed when available | Running PAIR Jobs |

- **Expert routing** scales each reported lookup rate against the quieter and
  busier groups in that sample. Bright cells fade after activity falls. The map
  describes shared model use and reveals no reasoning text.
- **Weight placement** colors the 576 reported groups by VRAM, peer, RAM or SSD.
  Placement stays static until Basalt changes it.
- **Inference** reads left to right over up to 36 samples. Each lower cell
  represents one concurrent request, up to eight. Upper cells show whole-node
  utilization in eighths during work, using the busiest reporting GPU or CPU
  when GPU metrics are unavailable. Concurrent models can share that load.
  Jobs routed outside PAIR can only appear through an engine's own telemetry.
  Very short Jobs may finish between samples.
- A dash indicates an unavailable rate. **Last** marks a previous observation.
  The unloaded sweep is decorative. Reduced motion disables the sweep and
  animated cooling. Offline nodes have no running monitor.

## Transport and privacy

The desktop requests one sample per second per visible running Basalt node,
with one outstanding poll per mounted view. The executing broker shares a
single loopback connection to the engine manager's observed Basalt port.
The consumer accepts only the state event stream and refuses redirects.
It reads lines up to 512 KiB and processes at most one every 400 ms.
The combined source event can contain unrelated data. The decoder selects
only model, phase, slot counts, rates and tier indices. It never subscribes
to logs. Remote reads use the pinned PAIR settings channel and require a
paired caller. No client API key or new listener is needed.

The broker holds the most recent frame in memory. It rejects samples older
than three seconds, expires demand after 3.5 seconds and cancels a stalled
stream after four seconds. The desktop drops unchanged samples after 3.2
seconds without a new timestamp and continues using Jobs and hardware.
Each visible node retains up to 24 engine/model series. Leaving the view or
hiding it stops sampling and clears the rolling display. Neither Jobs nor
the Usage ledger stores these frames.

## Validation and remaining checks

An isolated ARM64 broker read live Basalt expert samples. Observed states
included idle, reading, generating and return to idle. Fixtures cover model
loading, unloaded state, dense placement, malformed maps, stale data,
overlapping Jobs, reduced motion and offline nodes. A two-broker test
exercised authenticated frame transfer. Live model switching and a dense
Basalt model remain release checks to avoid unloading a working model.

On the test host, projecting a synthetic 576-cell event took about 64 µs.
In headless Chrome, two 60-second virtual runs with one synthetic active
monitor made 60 polls apiece, versus zero with the monitor closed.
Process CPU time including startup was 0.49–0.71 seconds open and 0.32–0.44
seconds closed. This measures a synthetic browser workload, not desktop GPU
cost. Four 80-token probes with and without a state subscriber varied from
0.53 to 1.47 seconds. A controlled sustained test on an otherwise quiet
machine is still needed to quantify the impact on inference throughput.
