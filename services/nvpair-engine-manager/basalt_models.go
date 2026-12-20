// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
)

type basaltConfig struct {
	path     string
	original []byte
	root     map[string]json.RawMessage
	entries  []json.RawMessage
}

func readBasaltConfig(l basaltLaunch) (basaltConfig, error) {
	var c basaltConfig
	home, err := os.UserHomeDir()
	if err != nil {
		return c, err
	}
	for i := 2; i+1 < len(l.fixed); i += 2 {
		if l.fixed[i] == "--config" {
			c.path = strings.Replace(l.fixed[i+1], "%h/", home+"/", 1)
		}
	}
	info, err := os.Lstat(c.path)
	if err != nil || !filepath.IsAbs(c.path) || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return c, errors.New("a regular Basalt JSON config is required")
	}
	c.original, err = os.ReadFile(c.path)
	if err != nil {
		return c, err
	}
	if json.Unmarshal(c.original, &c.root) != nil || string(c.root["version"]) != "2" || json.Unmarshal(c.root["models"], &c.entries) != nil || len(c.entries) == 0 {
		return c, errors.New("expected a Basalt v2 config with at least one model")
	}
	return c, nil
}

func (c basaltConfig) edit(alias, path string) ([]byte, string, error) {
	var entries []json.RawMessage
	var removed string
	for _, raw := range c.entries {
		var m struct{ Alias, Model string }
		if json.Unmarshal(raw, &m) != nil || m.Model == "" {
			return nil, "", errors.New("unsupported Basalt model entry")
		}
		if path != "" && (filepath.Clean(m.Model) == path || filepath.Base(m.Model) == filepath.Base(path)) {
			return nil, "", errors.New("this Basalt filename is already configured")
		}
		if m.Alias == alias {
			if path != "" || removed != "" {
				return nil, "", errors.New("duplicate Basalt alias")
			}
			removed = m.Model
			continue
		}
		entries = append(entries, raw)
	}
	if path != "" {
		entry, err := json.Marshal(map[string]string{"model": path, "alias": alias})
		if err != nil {
			return nil, "", err
		}
		entries = append(entries, entry)
	} else {
		if len(entries) == 0 {
			return nil, "", errors.New("Basalt requires one model. Add another before deleting this one")
		}
		if !filepath.IsAbs(removed) || filepath.Ext(removed) != ".basalt" {
			return nil, "", errors.New("no unique configured Basalt file for this alias")
		}
		for _, raw := range entries {
			var m struct{ Model string }
			_ = json.Unmarshal(raw, &m)
			if filepath.Clean(m.Model) == filepath.Clean(removed) {
				return nil, "", errors.New("another alias still uses this file")
			}
		}
	}
	var err error
	c.root["models"], err = json.Marshal(entries)
	if err != nil {
		return nil, "", err
	}
	out, err := json.MarshalIndent(c.root, "", "  ")
	return append(out, '\n'), removed, err
}

func (c basaltConfig) replace(next []byte) (func() error, error) {
	swap := func(old, new []byte) error {
		current, err := os.ReadFile(c.path)
		if err != nil || !bytes.Equal(current, old) {
			return errors.New("Basalt config changed outside PAIR. Refresh before retrying")
		}
		return writeOverrideBytes(c.path, new)
	}
	if err := swap(c.original, next); err != nil {
		return nil, err
	}
	return func() error { return swap(next, c.original) }, nil
}

func (e *Executor) registerBasalt(ctx context.Context, st *engineState, alias, path string) error {
	st.lockOperation()
	defer st.unlockOperation()
	launch, port, err := basaltService(st)
	if err != nil {
		return err
	}
	config, err := readBasaltConfig(launch)
	if err != nil {
		return err
	}
	next, removed, err := config.edit(alias, path)
	if err != nil {
		return err
	}
	ids, err := e.basaltIDs(ctx, port)
	if err != nil {
		return err
	}
	var original os.FileInfo
	if removed != "" {
		original, err = os.Lstat(removed)
		if err != nil || !original.Mode().IsRegular() || !slices.Contains(ids, alias) {
			return errors.New("cannot verify configured Basalt file")
		}
		f, err := os.Open(removed)
		if err != nil {
			return err
		}
		var magic [8]byte
		_, err = io.ReadFull(f, magic[:])
		f.Close()
		if err != nil || string(magic[:]) != "BASALTMF" {
			return errors.New("refusing to remove a non-Basalt file")
		}
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == alias })
	} else {
		ids = append(ids, alias)
		slices.Sort(ids)
	}
	if err = e.changeBasalt(ctx, st, launch, port, func() (func() error, error) { return config.replace(next) }, func(ctx context.Context) error {
		after, err := e.basaltIDs(ctx, port)
		if err != nil {
			return err
		}
		if !slices.Equal(ids, after) {
			return errors.New("Basalt did not accept the new model list")
		}
		return nil
	}); err != nil {
		return err
	}
	if removed != "" {
		now, err := os.Lstat(removed)
		if err != nil || !os.SameFile(original, now) {
			return errors.New("model unregistered but file changed. Retained on disk")
		}
		return os.Remove(removed)
	}
	return nil
}

func (e *Executor) deleteBasalt(ctx context.Context, st *engineState, alias string) (json.RawMessage, error) {
	if alias == "" {
		return nil, errors.New("Basalt model alias required")
	}
	if err := e.registerBasalt(ctx, st, alias, ""); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"success":true}`), nil
}

func copyBasalt(ctx context.Context, dst io.Writer, src io.Reader, file hfSibling, progress func(int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reader := bufio.NewReader(src)
	header, err := reader.Peek(8)
	if err != nil || string(header) != "BASALTMF" {
		return errors.New("invalid Basalt file header")
	}
	hash := sha256.New()
	buf := make([]byte, 1<<20)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > file.Size {
				return errors.New("Basalt file exceeds expected size")
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			hash.Write(buf[:n])
			progress(total)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("Basalt transfer interrupted")
		}
	}
	if total != file.Size || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), file.LFS.SHA256) {
		return errors.New("Basalt model size or SHA-256 mismatch")
	}
	return nil
}

func (e *Executor) pullBasalt(ctx context.Context, st *engineState, id string) (json.RawMessage, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 || !basaltFile(parts[2]) {
		return nil, errors.New("choose a single-file .basalt model from the catalog")
	}
	repo, name := parts[0]+"/"+parts[1], parts[2]
	alias := strings.TrimSuffix(name, ".basalt")
	launch, port, err := basaltService(st)
	if err != nil {
		return nil, err
	}
	config, err := readBasaltConfig(launch)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(config.path), "pair-models")
	target := filepath.Join(dir, name)
	if _, _, err = config.edit(alias, target); err != nil {
		return nil, err
	}
	row, err := basaltMetadata(ctx, e.client, hfModelsAPI, repo)
	if err != nil {
		return nil, err
	}
	var file hfSibling
	for _, s := range row.Siblings {
		if s.RFilename == name {
			file = s
			break
		}
	}
	if file.Size <= 8 || !sha256Re.MatchString(file.LFS.SHA256) {
		return nil, errors.New("no verified Basalt model file")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("invalid Basalt model store")
	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		return nil, errors.New("a file with this name already exists")
	}
	space, err := disk.Usage(dir)
	if err != nil || space.Free < uint64(file.Size)+(1<<30) {
		return nil, errors.New("insufficient free disk space on the Basalt node")
	}
	tmp, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	progress := func(stage string, pct int) {
		e.emitPullProgress(ProgressEvent{Engine: "basalt", Op: "pull", Model: id, Stage: stage, Percent: pct})
	}
	progress("downloading", 0)
	transfer, watch := newPullProgressWatchdog(ctx, 3*time.Minute)
	defer watch.stop()
	req, err := http.NewRequestWithContext(transfer, http.MethodGet, "https://huggingface.co/"+repo+"/resolve/main/"+name, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Basalt model download: HTTP %d", resp.StatusCode)
	}
	last := 0
	err = copyBasalt(transfer, tmp, resp.Body, file, func(n int64) {
		watch.recordProgress(id, n)
		pct := int(99 * float64(n) / float64(file.Size))
		if pct > last {
			last = pct
			progress("downloading", pct)
		}
	})
	if err != nil {
		return nil, watch.resolveError(transfer, err)
	}
	if err = tmp.Sync(); err != nil {
		return nil, err
	}
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	progress("waiting for idle", 99)
	if err = e.waitBasaltIdle(ctx, port); err != nil {
		return nil, err
	}
	if err = os.Link(tmp.Name(), target); err != nil {
		return nil, err
	}
	progress("registering", 99)
	if err = e.registerBasalt(ctx, st, alias, target); err != nil {
		// Only remove our own newly linked file after verified rollback.
		if current, readErr := readBasaltConfig(launch); readErr == nil && bytes.Equal(current.original, config.original) {
			a, _ := os.Lstat(tmp.Name())
			b, _ := os.Lstat(target)
			if a != nil && b != nil && os.SameFile(a, b) {
				os.Remove(target)
			}
		}
		return nil, err
	}
	progress("done", 100)
	return json.RawMessage(`{"success":true}`), nil
}
