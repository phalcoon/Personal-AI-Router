// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBasaltBuildInfo_OnlyVerifiedMissingMetadata(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "bin"), 0700))
	url := "https://github.com/jesdga95/basalt/releases/download/v0.10.0/basalt-v0.10.0-linux-arm64.tar.gz"
	path := filepath.Join(dir, "bin", "BUILD.json")
	require.Error(t, basaltBuildInfo(dir, "v0.7.3", url))
	require.NoFileExists(t, path)
	require.NoError(t, basaltBuildInfo(dir, "v0.10.0\n", url))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"version":"0.10.0"}`, string(data))
	require.NoError(t, os.WriteFile(path, []byte("vendor"), 0600))
	require.NoError(t, basaltBuildInfo(dir, "v0.10.0", url))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "vendor", string(data))
}

func TestBasaltDoctor_UsesTemporaryPortAndStagedPython(t *testing.T) {
	args, err := basaltDoctorArgs(nil)
	require.NoError(t, err)
	require.Equal(t, []string{"doctor", "--host", "127.0.0.1", "--port", "0"}, args)
	launch := basaltLaunch{fixed: []string{"/bin/basalt", "serve", "--python", "/old/python", "--config", "%h/models.json"}, args: []string{"--lazy"}, port: 8000}
	args, err = basaltDoctorArgs(&launch)
	require.NoError(t, err)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	require.Equal(t, []string{"doctor", "--config", home + "/models.json", "--lazy", "--host", "127.0.0.1", "--port", "0"}, args)
	require.Equal(t, 8000, launch.port)
	msg := basaltDoctorFailure([]byte("GPU OK\nbasalt doctor: error: port 8080 is not free /private"), context.Canceled)
	require.ErrorContains(t, msg, "port check")
	require.NotContains(t, msg.Error(), "private")
}

func TestBasaltManagement_Release(t *testing.T) {
	name := "basalt-v1.2.3-linux-arm64.tar.gz"
	asset := githubReleaseAsset{Name: name, BrowserDownloadURL: "https://github.com/jesdga95/basalt/releases/download/v1.2.3/" + name, Digest: "sha256:" + strings.Repeat("1", 64)}
	r := githubRelease{Tag: "v1.2.3", Assets: []githubReleaseAsset{asset}}
	f, err := basaltAsset(&r, "linux", "arm64")
	require.NoError(t, err)
	require.Equal(t, asset.BrowserDownloadURL, f.URL)
	_, err = basaltAsset(&r, "windows", "amd64")
	require.Error(t, err)
	r.Assets[0].Digest = ""
	_, err = basaltAsset(&r, "linux", "arm64")
	require.Error(t, err)
	r.Assets[0] = asset
	r.Assets[0].BrowserDownloadURL = "https://example.org/" + name
	_, err = basaltAsset(&r, "linux", "arm64")
	require.Error(t, err)
	r.Prerelease = true
	_, err = basaltAsset(&r, "linux", "arm64")
	require.Error(t, err)
}

func TestBasaltManagement_ConfigRollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	before := []byte(`{"version":2,"engine":{"max-running":4},"server":{"port":8100},"models":[{"alias":"first","model":"old.basalt","kv":"int8","max-context":400000}]}`)
	require.NoError(t, os.WriteFile(path, before, 0600))
	l := basaltLaunch{fixed: []string{"basalt", "serve", "--config", path}}
	c, err := readBasaltConfig(l)
	require.NoError(t, err)
	_, _, err = c.edit("first", "")
	require.Error(t, err)
	target := filepath.Join(dir, "new.basalt")
	data, _, err := c.edit("second", target)
	require.NoError(t, err)
	undo, err := c.replace(data)
	require.NoError(t, err)
	_, err = c.replace(data)
	require.Error(t, err)
	next, err := readBasaltConfig(l)
	require.NoError(t, err)
	out, removed, err := next.edit("second", "")
	require.NoError(t, err)
	require.Equal(t, target, removed)
	require.JSONEq(t, string(before), string(out))
	require.NoError(t, undo())
	restored, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, restored)
}

func TestBasaltManagement_CatalogAndTransfer(t *testing.T) {
	payload := "BASALTMF-example"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		row := fmt.Sprintf(`{"id":"demo/example-Basalt","gated":false,"siblings":[{"rfilename":"example-NVFP4.basalt","size":%d,"lfs":{"sha256":"%s"}},{"rfilename":"model-01.basalt"},{"rfilename":"../model.basalt"},{"rfilename":"demo.gguf"}]}`, len(payload), digest)
		if r.URL.Path == "/" {
			fmt.Fprintf(w, "[%s]", row)
			return
		}
		fmt.Fprint(w, row)
	}))
	defer server.Close()
	c := newCatalogService()
	c.baseURL = server.URL
	result, err := c.Catalog(t.Context(), "basalt", "linux", "arm64", "example", "")
	require.NoError(t, err)
	require.Len(t, result.Models, 1)
	require.Equal(t, "demo/example-Basalt/example-NVFP4.basalt", result.Models[0].ID)
	var file hfSibling
	file.Size = int64(len(payload))
	file.LFS.SHA256 = digest
	var out bytes.Buffer
	require.NoError(t, copyBasalt(t.Context(), &out, strings.NewReader(payload), file, func(int64) {}))
	require.Equal(t, payload, out.String())
	for _, invalid := range []string{"bad", payload + "x", payload[:10], payload[:len(payload)-1] + "X"} {
		require.Error(t, copyBasalt(t.Context(), io.Discard, strings.NewReader(invalid), file, func(int64) {}))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, copyBasalt(ctx, io.Discard, strings.NewReader(payload), file, func(int64) {}), context.Canceled)
	for _, bad := range []string{"../a.basalt", "x-02.basalt", "x-001-of-005.basalt", "a.gguf", "/file.basalt"} {
		require.False(t, basaltFile(bad))
	}
}

func TestBasaltManagement_RefusesBusyAndUnknown(t *testing.T) {
	e := basaltTestExecutor(t)
	for _, body := range []string{`{}`, `{"live":{"queued":1,"slots":{"active":0}}}`, `{"live":{"queued":0,"slots":{"active":1}}}`, `{"live":{"queued":0,"slots":{"active":0,"queue_depth":2}}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		require.Error(t, e.basaltIdle(t.Context(), server.Listener.Addr().(*net.TCPAddr).Port))
		server.Close()
	}
}

func TestBasaltManagement_LiveReadOnly(t *testing.T) {
	if os.Getenv("NVPAIR_TEST_BASALT_FEEDS") == "" {
		t.Skip("optional public feed check")
	}
	c := newCatalogService()
	result, err := c.Catalog(t.Context(), "basalt", "linux", "arm64", "", "")
	require.NoError(t, err)
	require.NotEmpty(t, result.Models)
	t.Logf("%d single-file models", len(result.Models))
	if os.Getenv("NVPAIR_TEST_BASALT_SERVICE") == "" {
		return
	}
	e := basaltTestExecutor(t)
	offer, err := e.CheckEngineUpdate(t.Context(), "basalt")
	require.NoError(t, err)
	if offer != nil {
		require.Equal(t, "managed", offer.InstallType)
		t.Log(offer.CurrentVersion, offer.LatestVersion)
	}
	st, err := e.state("basalt")
	require.NoError(t, err)
	launch, port, err := basaltService(st)
	require.NoError(t, err)
	cfg, err := readBasaltConfig(launch)
	require.NoError(t, err)
	ids, err := e.basaltIDs(t.Context(), port)
	require.NoError(t, err)
	require.Len(t, ids, len(cfg.entries))
}
