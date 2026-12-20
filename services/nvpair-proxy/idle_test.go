// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/modelrequest"
	"testing"
	"time"
)

func TestIdleTracker_WaitsForAllRequestsAndRestartsFromCompletion(t *testing.T) {
	var idle idleTracker
	check := modelrequest.IdleInventory{Minutes: 15, Loaded: []string{"model"}}
	now := time.Now()
	require.False(t, idle.claim(check, now.Add(-time.Hour)))
	first, err := idle.begin(t.Context())
	require.NoError(t, err)
	second, err := idle.begin(t.Context())
	require.NoError(t, err)
	first()
	first()
	assert.False(t, idle.claim(check, now.Add(time.Hour)))
	second()
	assert.False(t, idle.claim(check, now.Add(14*time.Minute)))
	require.True(t, idle.claim(check, time.Now().Add(15*time.Minute)))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = idle.begin(ctx)
	require.ErrorIs(t, err, context.Canceled)
	idle.finish()
	release, err := idle.begin(t.Context())
	require.NoError(t, err)
	release()
}

func TestIdleTracker_RespectsDisabledTimerAndChangedInventory(t *testing.T) {
	var idle idleTracker
	check := modelrequest.IdleInventory{Minutes: -1, Loaded: []string{"model"}}
	now := time.Now()
	assert.False(t, idle.claim(check, now))
	assert.False(t, idle.claim(check, now.Add(time.Hour)))
	check.Minutes = 1
	check.Loaded = []string{"second"}
	assert.False(t, idle.claim(check, now.Add(2*time.Hour)))
	assert.True(t, idle.claim(check, now.Add(2*time.Hour+time.Minute)))
	idle.finish()
}
