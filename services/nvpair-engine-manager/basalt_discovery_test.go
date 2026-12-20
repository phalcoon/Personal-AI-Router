// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func basaltTestExecutor(t *testing.T) *Executor {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("Basalt platform")
	}
	reg := loadWithOverrides(t, t.TempDir())
	m, ok := reg.Get("basalt")
	require.True(t, ok)
	return newTestExecutor(t, m)
}

func TestBasaltDiscovery_AdoptsVerifiedEndpointOnly(t *testing.T) {
	e := basaltTestExecutor(t)
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"basalt":{"version":"0.10"}}`)
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, good.URL+"/props", http.StatusFound)
	}))
	defer bad.Close()
	st, err := e.state("basalt")
	require.NoError(t, err)
	require.False(t, e.probe(t.Context(), st.plat.Runtime.Ready, bad.Listener.Addr().(*net.TCPAddr).Port))
	port := good.Listener.Addr().(*net.TCPAddr).Port
	// A test binary staged as basalt-test exercises OS listener discovery
	// with no path, service or port hint, even on a node serving real traffic.
	if strings.HasPrefix(filepath.Base(os.Args[0]), "basalt-test") {
		st.port = 1
		t.Setenv("BASALT_PORT", "")
	} else {
		t.Setenv("BASALT_PORT", strconv.Itoa(port))
	}
	status, err := e.Status("basalt")
	require.NoError(t, err)
	require.True(t, status.Healthy && status.Installed && status.Running)
	require.Equal(t, port, status.Port)
	require.Empty(t, st.statusRuns)
	require.ErrorContains(t, e.doStop(st, "basalt"), "externally")
	require.True(t, e.probe(t.Context(), st.plat.Runtime.Ready, port))
}

func TestBasaltDiscovery_PortableInstall(t *testing.T) {
	root := t.TempDir()
	name := "basalt"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(root, "custom location", "bin", name)
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0700))
	require.NoError(t, os.WriteFile(bin, nil, 0700))
	t.Setenv("BASALT_BIN", "")
	t.Setenv("BASALT_HOME", filepath.Dir(filepath.Dir(bin)))
	t.Setenv("PATH", "")
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	e := basaltTestExecutor(t)
	st, err := e.state("basalt")
	require.NoError(t, err)
	require.Equal(t, bin, basaltInstallation(st))
	config := filepath.Join(root, "custom config.json")
	require.NoError(t, os.WriteFile(config, nil, 0600))
	t.Setenv("BASALT_CONFIG", config)
	rt, err := basaltRuntime(st.plat.Runtime, bin, root)
	require.NoError(t, err)
	require.Equal(t, "process", rt.Mode)
	launch, err := resolveProcessLaunch(rt, bin, map[string]string{"port": "9876"}, false)
	require.NoError(t, err)
	require.Equal(t, []string{"serve", "--config", config, "--host", "127.0.0.1", "--port", "9876"}, launch.Args)
	require.Equal(t, "command", st.plat.Runtime.Mode)
}

func TestBasaltDiscovery_CustomUserService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd")
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	dir := filepath.Join(home, "systemd", "user")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "basalt.service"), []byte("[Service]\nExecStart=/bin/true"), 0600))
	path := filepath.Join(dir, "inference.service")
	require.NoError(t, os.WriteFile(path, []byte("[Service]\nExecStart=/opt/custom/bin/basalt serve --port 9100"), 0600))
	require.Equal(t, path, basaltUserUnit(home))
}

func TestBasaltInstall_Compatibility(t *testing.T) {
	require.False(t, basaltSupportedGPU("8.9\n8.9"))
	require.True(t, basaltSupportedGPU("8.9\n12.0\n"))
	require.True(t, basaltSupportedGPU("12.1"))
	for _, platform := range []string{"windows", "linux"} {
		for _, arch := range []string{"amd64", "arm64"} {
			release, err := basaltRelease(platform, arch)
			require.NoError(t, err)
			require.Len(t, release.SHA256, 64)
			require.NoError(t, validateDownloadURL(release.URL))
		}
	}
}

func TestBasaltInstall_OfficialArchive(t *testing.T) {
	archive := os.Getenv("NVPAIR_TEST_BASALT_ARCHIVE")
	if archive == "" {
		t.Skip("optional offline release validation")
	}
	release, err := basaltRelease(runtime.GOOS, runtime.GOARCH)
	require.NoError(t, err)
	bytes, err := os.ReadFile(archive)
	require.NoError(t, err)
	require.Equal(t, release.SHA256, fmt.Sprintf("%x", sha256.Sum256(bytes)))
	_, err = unpackBasalt(t.Context(), "tar", archive, t.TempDir())
	require.NoError(t, err)
}

func TestBasaltDiscovery_NodeReadOnly(t *testing.T) {
	expected := os.Getenv("NVPAIR_TEST_BASALT_PORT")
	if expected == "" {
		t.Skip("optional live Basalt check")
	}
	e := basaltTestExecutor(t)
	st, err := e.state("basalt")
	require.NoError(t, err)
	status, err := e.Status("basalt")
	require.NoError(t, err)
	require.True(t, status.Installed && status.Healthy && status.Running)
	require.Equal(t, expected, strconv.Itoa(status.Port))
	require.Contains(t, basaltListeners(t.Context()), status.Port)
	if os.Getenv("NVPAIR_TEST_BASALT_SERVICE") != "" {
		state := e.launchStateLocked("basalt", st)
		require.True(t, state.Editable, state.Reason)
	}
}
