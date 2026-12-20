// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	settings "nvpair-shared/enginesettings"
)

// The service owns its executable, config, Python interpreter and network policy.
// Never pass client arguments to systemctl or expose the full unit over RPC.
type basaltLaunch struct {
	unit  string
	fixed []string
	args  []string
	port  int
}

var basaltPath = regexp.MustCompile(`^(%h|)/[a-zA-Z0-9_./+-]+$`)
var basaltNumber = regexp.MustCompile(`^[0-9]{1,9}$`)

func basaltFlags(tokens []string) ([]string, int, error) {
	var args []string
	port := 0
	seen := map[string]bool{}
	for len(tokens) > 0 {
		flag, v, attached := strings.Cut(tokens[0], "=")
		tokens = tokens[1:]
		if seen[flag] {
			return nil, 0, errors.New("duplicate Basalt setting")
		}
		seen[flag] = true
		switch flag {
		case "--lazy", "--fit-max-tokens", "--grammar", "--no-grammar":
			if attached {
				return nil, 0, errors.New("unexpected value for " + flag)
			}
			args = append(args, flag)
		case "--port", "--idle-unload", "--idle-sleep", "--model-cache-mib", "--max-payload-mib", "--max-running", "--min-free-vram-mib", "--max-context":
			if !attached && len(tokens) > 0 {
				v = tokens[0]
				tokens = tokens[1:]
			}
			if !basaltNumber.MatchString(v) {
				return nil, 0, errors.New("expected an unsigned integer for " + flag)
			}
			n, _ := strconv.Atoi(v)
			if n == 0 && !slices.Contains([]string{"--idle-unload", "--idle-sleep", "--model-cache-mib", "--min-free-vram-mib"}, flag) {
				return nil, 0, errors.New("expected a positive value for " + flag)
			}
			if flag == "--port" {
				if n > 65535 {
					return nil, 0, errors.New("invalid Basalt port")
				}
				port = n
			} else {
				args = append(args, flag, v)
			}
		default:
			return nil, 0, errors.New("unsupported Basalt option. Edit service paths, authentication and network policy on the host")
		}
	}
	if seen["--grammar"] && seen["--no-grammar"] {
		return nil, 0, errors.New("conflicting grammar options")
	}
	return args, port, nil
}

func parseBasaltUnit(unit string) (basaltLaunch, error) {
	var fields []string
	inService := false
	for _, line := range strings.Split(unit, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inService = line == "[Service]"
		}
		if !inService || !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		fields = strings.Fields(strings.TrimPrefix(line, "ExecStart="))
	}
	if len(fields) < 2 || !basaltPath.MatchString(fields[0]) || filepath.Base(fields[0]) != "basalt" || fields[1] != "serve" {
		return basaltLaunch{}, errors.New("expected a direct basalt serve command in the user unit")
	}
	l := basaltLaunch{fixed: fields[:2:2]}
	var flags []string
	for i := 2; i < len(fields); i++ {
		if fields[i] == "--config" || fields[i] == "--python" {
			if i+1 >= len(fields) || !basaltPath.MatchString(fields[i+1]) {
				return l, errors.New("unsupported Basalt service path")
			}
			l.fixed = append(l.fixed, fields[i], fields[i+1])
			i++
		} else {
			flags = append(flags, fields[i])
		}
	}
	var err error
	l.args, l.port, err = basaltFlags(flags)
	return l, err
}

func readBasaltLaunch(unit string) (basaltLaunch, error) {
	if unit == "" || basaltUnitName(unit) != unit {
		return basaltLaunch{}, errors.New("Launch options are managed by the Basalt configuration or external launcher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "systemctl", "--user", "cat", unit).Output()
	if err != nil {
		return basaltLaunch{}, errors.New("cannot read the Basalt user service")
	}
	launch, err := parseBasaltUnit(string(data))
	launch.unit = unit
	return launch, err
}

func basaltLaunchState(state settings.LaunchState, unit string) settings.LaunchState {
	if state.Adopted && !basaltOwnsPort(unit, state.EffectivePort) {
		unit = ""
	}
	launch, err := readBasaltLaunch(unit)
	if err != nil {
		state.Reason = err.Error()
		return state
	}
	state.LaunchText, _ = formatLaunchText(launch.args)
	if launch.port > 0 {
		state.ServerPort = launch.port
	}
	state.Editable = true
	return state
}

func previewBasalt(current settings.LaunchState, p settings.Request) settings.Preview {
	r := settings.Preview{Settings: p.Settings, Errors: map[string]string{}}
	if !current.Editable {
		r.Errors["launchText"] = current.Reason
		return r
	}
	tokens, err := parseLaunchText(p.Settings.LaunchText)
	if err != nil {
		r.Errors["launchText"] = err.Error()
		return r
	}
	args, port, err := basaltFlags(tokens)
	if err != nil {
		r.Errors["launchText"] = err.Error()
		return r
	}
	if port != 0 && port != p.Settings.ServerPort {
		switch p.Resolution {
		case "server":
		case "launch":
			r.Settings.ServerPort = port
		default:
			r.Conflict = &settings.Conflict{ServerPort: p.Settings.ServerPort, LaunchPort: port}
			return r
		}
	}
	r.Args = args
	r.Settings.LaunchText, _ = formatLaunchText(args)
	r.Restart = current.Running && (current.LaunchText != r.Settings.LaunchText || current.ServerPort != r.Settings.ServerPort)
	return r
}

// A separate user drop-in leaves the original unit and its release override
// intact. A rollback restores the previous drop-in and effective port.
func installBasaltOverride(launch basaltLaunch, preview settings.Preview) (func() error, error) {
	home, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "systemd", "user", launch.unit+".d")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "99-nvpair.conf")
	previous, err := os.ReadFile(path)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return nil, err
	}
	const marker = "# Managed by PAIR\n"
	if !missing && !strings.HasPrefix(string(previous), marker) {
		return nil, errors.New("existing 99-nvpair.conf is not owned by PAIR")
	}
	reload := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
	}
	undo := func() error {
		var err error
		if missing {
			err = os.Remove(path)
		} else {
			err = writeOverrideBytes(path, previous)
		}
		return errors.Join(err, reload())
	}
	line := fmt.Sprintf("%s[Service]\nExecStart=\nExecStart=%s --port %d %s\n", marker, strings.Join(launch.fixed, " "), preview.Settings.ServerPort, strings.Join(preview.Args, " "))
	if err = writeOverrideBytes(path, []byte(line)); err != nil {
		return nil, err
	}
	if err = reload(); err != nil {
		return nil, errors.Join(err, undo())
	}
	after, err := readBasaltLaunch(launch.unit)
	if err != nil || after.port != preview.Settings.ServerPort || !slices.Equal(after.args, preview.Args) || !slices.Equal(after.fixed, launch.fixed) {
		return nil, errors.Join(errors.New("Basalt unit did not accept the override"), undo())
	}
	return undo, nil
}

func (e *Executor) configureBasalt(ctx context.Context, st *engineState, old settings.LaunchState, preview settings.Preview, rebind func() error) (settings.LaunchState, error) {
	st.mu.Lock()
	unit := basaltUnitName(st.binPath)
	st.mu.Unlock()
	if old.Adopted && !basaltOwnsPort(unit, old.EffectivePort) {
		return old, errors.New("Basalt is managed externally")
	}
	launch, err := readBasaltLaunch(unit)
	if err != nil {
		return old, err
	}
	current, _ := formatLaunchText(launch.args)
	if current != old.LaunchText || !old.Editable {
		return old, errors.New("Basalt settings changed. Refresh before applying")
	}
	undo, err := installBasaltOverride(launch, preview)
	if err != nil {
		return old, err
	}
	setPort := func(port int) {
		st.mu.Lock()
		st.plat.Runtime.Port = port
		st.port = port
		st.mu.Unlock()
	}
	if old.Running {
		if err = e.doStop(st, "basalt"); err != nil {
			return old, errors.Join(err, undo())
		}
	}
	err = e.persistPort("basalt", preview.Settings.ServerPort)
	if err == nil {
		setPort(preview.Settings.ServerPort)
		err = rebind()
	}
	if err == nil && old.Running {
		err = e.doStart(ctx, st, "basalt", startOpts{RequireOwned: true})
	}
	if err != nil {
		restore := undo()
		setPort(old.ServerPort)
		err = errors.Join(err, restore, e.persistPort("basalt", old.ServerPort))
		if restore == nil && old.Running {
			retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			err = errors.Join(err, e.doStart(retry, st, "basalt", startOpts{RequireOwned: true}))
		}
	}
	e.emitState("basalt")
	return e.launchStateLocked("basalt", st), err
}
