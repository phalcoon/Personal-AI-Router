// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workloadstore

import (
	"encoding/json"

	"nvpair-shared/jobmetrics"
)

// metadata is the complete approved workload projection for history, replay
// and broadcast. Never extend it with opaque request or response objects.
type metadata struct {
	Detail         *jobmetrics.Detail `json:"detail,omitempty"`
	ID             string             `json:"id"`
	Model          string             `json:"model"`
	Engine         string             `json:"engine"`
	RunID          string             `json:"runId,omitempty"`
	State          string             `json:"state"`
	OriginatedFrom string             `json:"originatedFrom"`
	ScheduledOn    string             `json:"scheduledOn,omitempty"`
	CreatedAt      int64              `json:"createdAt"`
	StartedAt      *int64             `json:"startedAt"`
	CompletedAt    *int64             `json:"completedAt"`
	Error          *string            `json:"error"`
	RequesterID    *string            `json:"requesterId"`
	Seq            int64              `json:"seq,omitempty"`
}

func metadataOnly(raw json.RawMessage) (json.RawMessage, bool) {
	var m metadata
	if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" || m.OriginatedFrom == "" {
		return nil, false
	}
	if m.Error != nil {
		*m.Error = jobmetrics.SafeFailure(*m.Error)
	}
	m.Detail = m.Detail.Clean()
	data, err := json.Marshal(m)
	return data, err == nil
}

// LifecycleMetadata filters the envelope as well as its nested workload before
// any fan-out. Removals have a separate wire shape.
func LifecycleMetadata(params json.RawMessage) (json.RawMessage, bool) {
	var env struct {
		Info json.RawMessage `json:"workloadInfo"`
	}
	if err := json.Unmarshal(params, &env); err != nil {
		return nil, false
	}
	info, ok := metadataOnly(env.Info)
	if !ok {
		return nil, false
	}
	env.Info = info
	out, err := json.Marshal(env)
	return out, err == nil
}
