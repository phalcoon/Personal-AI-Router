// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestGGUFInventory_RefreshesLocalModels(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"one.gguf", "mmproj-one.gguf", "part-00001-of-00002.gguf", "part-00002-of-00002.gguf", "notes.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	raw, err := ggufInventory(dir)
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":[{"id":"one.gguf"},{"id":"part-00001-of-00002.gguf"}]}`, string(raw))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "two.gguf"), nil, 0600))
	raw, err = ggufInventory(dir)
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":[{"id":"one.gguf"},{"id":"part-00001-of-00002.gguf"},{"id":"two.gguf"}]}`, string(raw))
}

func TestGGUFPath_RejectsTraversalAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	_, err := ggufPath(dir, "../outside.gguf")
	require.Error(t, err)
	file := filepath.Join(t.TempDir(), "outside.gguf")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	if err := os.Symlink(file, filepath.Join(dir, "link.gguf")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err = ggufPath(dir, "link.gguf")
	require.Error(t, err)
}

func TestBasalt_SeparatesConfiguredAndResidentModels(t *testing.T) {
	reg := loadWithOverrides(t, t.TempDir())
	manifest, ok := reg.Get("basalt")
	require.True(t, ok)
	data := []byte(`{"data":[{"id":"cold","status":{"value":"unloaded"}},{"id":"hot","status":{"value":"loaded"}}]}`)
	assert.Equal(t, []string{"cold", "hot"}, extractStrings(data, manifest.Actions["list_models"].Result))
	assert.Equal(t, []string{"hot"}, extractStrings(data, manifest.Actions["loaded_models"].Result))
}
