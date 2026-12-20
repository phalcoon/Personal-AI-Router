// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var ggufShard = regexp.MustCompile("(?i)-([0-9]{5})-of-[0-9]{5}[.]gguf$")

func ggufFile(name string) bool {
	if !strings.EqualFold(filepath.Ext(name), ".gguf") || strings.HasPrefix(strings.ToLower(name), "mmproj") || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\r\n") {
		return false
	}
	parts := ggufShard.FindStringSubmatch(name)
	return parts == nil || parts[1] == "00001"
}

func ggufPath(dir, id string) (string, error) {
	if !filepath.IsAbs(dir) || !fs.ValidPath(id) || !ggufFile(filepath.Base(id)) || strings.HasPrefix(id, "-") {
		return "", errors.New("invalid GGUF model ID")
	}
	path := filepath.Join(dir, filepath.FromSlash(id))
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", errors.New("model must be a local file in the configured GGUF directory")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("GGUF model unavailable")
	}
	return path, nil
}

func ggufInventory(dir string) (json.RawMessage, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("GGUF directory must be absolute")
	}
	entries := []map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() || !ggufFile(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		id := filepath.ToSlash(rel)
		if _, err := ggufPath(dir, id); err == nil {
			entries = append(entries, map[string]string{"id": id})
		}
		return nil
	})
	if err != nil && !(os.IsNotExist(err) && len(entries) == 0) {
		return nil, err
	}
	return json.Marshal(map[string]any{"data": entries})
}
