// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workloadstore

import (
	"fmt"
	"os"

	"nvpair-shared/usage"
)

// Load all available history first. The broker rolls up before applying the
// cluster cutoff. Standalone tests and other store callers keep their bounds.
func (s *Store) ManagedHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxAgeMs = 0
	s.historyCap = 0
}

func (s *Store) Expired(completed int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retention != nil && (s.retention.Detail == 0 || completed < s.retention.Cut(0, s.now().UnixMilli()))
}

func (s *Store) Retain(r usage.Retention, preview bool) ([]Key, error) {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := r.Cut(0, s.now().UnixMilli())
	var expired []Key
	for k, rec := range s.records {
		if rec.Terminal && (r.Detail == 0 || completionOrder(rec) < cut) {
			expired = append(expired, k)
			if !preview {
				delete(s.records, k)
			}
		}
	}
	if preview {
		return expired, nil
	}
	changed := s.retention == nil || s.retention.Detail != r.Detail || s.retention.Floors[0] != r.Floors[0]
	s.retention = &r
	if s.path == "" || !changed && len(expired) == 0 && !s.scrubPending {
		return expired, nil
	}
	s.scrubPending = true
	s.dirty = true
	if err := writeSnapshotFile(s.path, s.historyInfosLocked()); err != nil {
		return expired, err
	}
	// Rewrite rotations through the same projection. A corrupt primary must
	// never make data removed by a retention change visible again.
	for i := 1; i <= s.rotations; i++ {
		path := fmt.Sprintf("%s.%d", s.path, i)
		rows, err := readSnapshotFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			if err := writeSnapshotFile(path, nil); err != nil {
				return expired, err
			}
			continue
		}
		kept := rows[:0]
		for _, raw := range rows {
			clean, ok := metadataOnly(raw)
			if !ok {
				continue
			}
			in, ok := ParseIncoming(clean)
			if ok && r.Detail != 0 && in.CompletedAt >= cut {
				kept = append(kept, clean)
			}
		}
		if err := writeSnapshotFile(path, kept); err != nil {
			return expired, err
		}
	}
	s.scrubPending = false
	s.dirty = false
	return expired, nil
}
