// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	settings "nvpair-shared/enginesettings"
)

func TestBasalt_ReservesOnlyConfiguredOrLivePorts(t *testing.T) {
	state := settings.LaunchState{Engine: "basalt", ServerPort: 8000, EffectivePort: 8200}
	assert.Zero(t, configuredServerPort(state), "discovery alone must not block the vLLM proxy")
	state.Running = true
	assert.Equal(t, 8200, configuredServerPort(state))
	state.Running, state.Editable = false, true
	assert.Equal(t, 8000, configuredServerPort(state), "stopped services keep their configured port")
	assert.Equal(t, 8001, configuredServerPort(settings.LaunchState{Engine: "vllm", ServerPort: 8001}))
}

func TestBasalt_UsesEffectiveUnitWithoutExposingPaths(t *testing.T) {
	unit := `[Service]
ExecStart=%h/old/basalt serve --lazy
[Service]
ExecStart=
ExecStart=%h/new/bin/basalt serve --config %h/config.json --python %h/venv/bin/python --lazy --idle-unload 900 --port 8100`
	launch, err := parseBasaltUnit(unit)
	require.NoError(t, err)
	assert.Equal(t, []string{"%h/new/bin/basalt", "serve", "--config", "%h/config.json", "--python", "%h/venv/bin/python"}, launch.fixed)
	assert.Equal(t, []string{"--lazy", "--idle-unload", "900"}, launch.args)
	assert.Equal(t, 8100, launch.port)
}

func TestBasalt_RejectsChangesOutsideRuntimeOptions(t *testing.T) {
	for _, s := range []string{"--python /tmp/program", "--config /tmp/model", "--host 0.0.0.0", "--api-key hidden", "--idle-unload 1\nExecStart=/bin/true", "--port 99999", "--lazy --lazy", "--idle-sleep -1", "--idle-unload 20%h"} {
		r := previewBasalt(settings.LaunchState{Editable: true}, settings.Request{Settings: settings.Config{ServerPort: 8000, LaunchText: s}})
		assert.NotEmpty(t, r.Errors, "should reject %q", s)
	}
}

func TestBasalt_SeparatesProxyRebindFromEngineRestart(t *testing.T) {
	current := settings.LaunchState{Running: true, Editable: true, ServerPort: 8000, LaunchText: "--lazy --idle-unload 900"}
	req := settings.Request{Settings: settings.Config{ServerPort: 8000, ProxyPort: 18005, LaunchText: current.LaunchText}}
	r := previewBasalt(current, req)
	require.Empty(t, r.Errors)
	assert.False(t, r.Restart)
	req.Settings.LaunchText = "--lazy --idle-unload=300"
	r = previewBasalt(current, req)
	require.Empty(t, r.Errors)
	assert.True(t, r.Restart)
	assert.Equal(t, "--lazy --idle-unload 300", r.Settings.LaunchText)
}
