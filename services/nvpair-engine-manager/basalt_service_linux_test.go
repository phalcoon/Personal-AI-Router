// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// Exercise the real service lifecycle without a systemd connection, an engine
// installation or any weights. The fake control command talks only to the
// test's private loopback controller.
func TestBasaltManagement_ServiceTransaction(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("requires curl")
	}
	if _, err := exec.LookPath("ss"); err != nil {
		t.Skip("requires ss")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	unit := filepath.Join(root, "systemd/user/test-fixture.service")
	require.NoError(t, os.MkdirAll(filepath.Dir(unit), 0700))
	config := filepath.Join(root, "models.json")
	before := []byte(`{"version":2,"models":[{"alias":"old","model":"old.basalt","max-running":4}]}`)
	require.NoError(t, os.WriteFile(config, before, 0600))
	var mu sync.Mutex
	var server *http.Server
	addr := "127.0.0.1:0"
	start := func() error {
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			return err
		}
		addr = l.Addr().String()
		server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/fixture-props":
				fmt.Fprint(w, `{"basalt":{"version":"1.0.0"}}`)
			case "/metrics":
				fmt.Fprint(w, `{"live":{"slots":{"active":0},"queued":0}}`)
			case "/v1/models":
				var c struct{ Models []struct{ Alias string } }
				data, _ := os.ReadFile(config)
				_ = json.Unmarshal(data, &c)
				var rows []map[string]string
				for _, m := range c.Models {
					rows = append(rows, map[string]string{"id": m.Alias})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
			}
		})}
		go server.Serve(l)
		return nil
	}
	require.NoError(t, start())
	defer func() { mu.Lock(); defer mu.Unlock(); server.Close() }()
	_, number, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(number)
	require.NoError(t, os.WriteFile(unit, []byte(fmt.Sprintf("[Service]\nExecStart=/opt/fixture/basalt serve --config %s --port %d\n", config, port)), 0600))
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/show":
			fmt.Fprint(w, os.Getpid())
		case "/cat":
			b, _ := os.ReadFile(unit)
			w.Write(b)
		case "/stop":
			server.Close()
		case "/start":
			if err := start(); err != nil {
				http.Error(w, "start", 500)
			}
		default:
			http.Error(w, "unexpected command", 400)
		}
	}))
	defer ctrl.Close()
	script := "#!/bin/sh\nset -eu\n[ \"$1\" = --user ] && [ \"$3\" = test-fixture.service ] || exit 1\nexec curl --noproxy '*' -fsS " + ctrl.URL + "/\"$2\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "systemctl"), []byte(script), 0700))
	e := basaltTestExecutor(t)
	st, err := e.state("basalt")
	require.NoError(t, err)
	st.port = port
	st.plat.Runtime.Ready.HTTP = "http://127.0.0.1:{port}/fixture-props"
	st.plat.Runtime.Ready.TimeoutS = 3
	st.plat.Runtime.Health = nil
	status, err := e.Status("basalt")
	require.NoError(t, err)
	require.True(t, status.Running)
	file := filepath.Join(root, "added.basalt")
	require.NoError(t, os.WriteFile(file, []byte("BASALTMF-test"), 0600))
	require.NoError(t, e.registerBasalt(t.Context(), st, "added", file))
	_, err = e.ModelDelete(t.Context(), "basalt", "added")
	require.NoError(t, err)
	require.NoFileExists(t, file)
	launch, _, err := basaltService(st)
	require.NoError(t, err)
	c, err := readBasaltConfig(launch)
	require.NoError(t, err)
	next, _, err := c.edit("broken", file)
	require.NoError(t, err)
	st.lockOperation()
	err = e.changeBasalt(t.Context(), st, launch, port, func() (func() error, error) { return c.replace(next) }, func(context.Context) error { return errors.New("verification failure") })
	st.unlockOperation()
	require.ErrorContains(t, err, "verification failure")
	actual, err := os.ReadFile(config)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(actual))
	ids, err := e.basaltIDs(t.Context(), port)
	require.NoError(t, err)
	require.Equal(t, []string{"old"}, ids)
}
