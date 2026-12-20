// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	sysnet "github.com/shirou/gopsutil/v4/net"
)

type basaltDiscovery struct {
	mu               sync.Mutex
	checked, scanned time.Time
	unit             string
	port             int
}

var basaltServiceName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.@-]*\.service$`)

func basaltUnitName(path string) string {
	name := filepath.Base(path)
	if runtime.GOOS == "linux" && basaltServiceName.MatchString(name) {
		return name
	}
	return ""
}

func basaltUserUnit(home string) string {
	config, _ := os.UserConfigDir()
	dirs := []string{filepath.Join(config, "systemd", "user"), filepath.Join(home, ".local/share/systemd/user"), "/etc/systemd/user", "/usr/lib/systemd/user"}
	seen := map[string]bool{}
	var found string
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		entries, _ := os.ReadDir(dir)
		for _, ent := range entries {
			name := ent.Name()
			if seen[name] || basaltUnitName(name) == "" {
				continue
			}
			seen[name] = true
			path := filepath.Join(dir, name)
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if _, err := parseBasaltUnit(string(data)); err == nil {
				if name == "basalt.service" {
					return path
				}
				if found == "" {
					found = path
				}
			}
		}
	}
	return found
}

func basaltInstallation(st *engineState) string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "linux" {
		d := &st.basaltDiscovery
		d.mu.Lock()
		if time.Since(d.scanned) > 20*time.Second {
			d.unit = basaltUserUnit(home)
			d.scanned = time.Now()
		}
		unit := d.unit
		d.mu.Unlock()
		if unit != "" {
			return unit
		}
	}
	name := "basalt"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path, _ := exec.LookPath(name)
	paths := []string{os.Getenv("BASALT_BIN"), filepath.Join(st.installDir, "release", "bin", name), path}
	for _, dir := range []string{home, filepath.Join(home, ".local", "opt"), "/opt", os.Getenv("ProgramFiles")} {
		if !filepath.IsAbs(dir) {
			continue
		}
		releases, _ := filepath.Glob(filepath.Join(dir, "basalt-v*", "bin", name))
		for _, p := range releases {
			if fileExists(filepath.Join(filepath.Dir(filepath.Dir(p)), "uv.lock")) {
				paths = append(paths, p)
			}
		}
	}
	for _, root := range []string{os.Getenv("BASALT_HOME"), filepath.Join(home, ".local"), filepath.Join(home, "basalt"), filepath.Join(home, ".basalt"), "/opt/basalt", "/usr/local", "/usr", filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Basalt"), filepath.Join(os.Getenv("ProgramFiles"), "Basalt")} {
		paths = append(paths, filepath.Join(root, "bin", name), filepath.Join(root, name))
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			continue
		}
		if f, err := os.Stat(p); err == nil && f.Mode().IsRegular() && (runtime.GOOS == "windows" || f.Mode()&0111 != 0) {
			return p
		}
	}
	return ""
}

func basaltOwnsPort(unit string, port int) bool {
	if unit == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit, "-p", "MainPID", "--value").Output()
	if err != nil {
		return false
	}
	pid, _, ok := pidOnPort(port)
	return ok && pid > 0 && strconv.Itoa(pid) == strings.TrimSpace(string(b))
}

func basaltServiceRuntime(rt Runtime, unit string) Runtime {
	rt.Start = [][]string{{"systemctl", "--user", "start", unit}}
	stop := *rt.Stop
	stop.Cmd = []string{"systemctl", "--user", "stop", unit}
	rt.Stop = &stop
	return rt
}

func basaltRuntime(rt Runtime, bin, modelsDir string) (Runtime, error) {
	if unit := basaltUnitName(bin); unit != "" {
		if _, err := readBasaltLaunch(unit); err != nil {
			return rt, err
		}
		return basaltServiceRuntime(rt, unit), nil
	}
	home, _ := os.UserHomeDir()
	for _, config := range []string{os.Getenv("BASALT_CONFIG"), filepath.Join(modelsDir, "basalt_config.json"), filepath.Join(home, ".config/basalt/basalt_config.json"), filepath.Join(filepath.Dir(filepath.Dir(bin)), "basalt_config.json")} {
		if !filepath.IsAbs(config) {
			continue
		}
		if info, err := os.Stat(config); err == nil && info.Mode().IsRegular() {
			rt.Mode = "process"
			rt.Bin = bin
			rt.Start = nil
			rt.LaunchArgs = nil
			rt.Args = []string{"serve", "--config", config, "--host", "127.0.0.1", "--port", "{port}"}
			return rt, nil
		}
	}
	return rt, errors.New("Set up at least one model in ~/.config/basalt/basalt_config.json or set BASALT_CONFIG to its absolute path before starting Basalt")
}

// Restrict automatic probes to local listeners with plausible serving processes.
// Only /props with a Basalt identity can result in adoption.
func basaltListeners(ctx context.Context) []int {
	var ports []int
	var native []int
	listeners, _ := sysnet.ConnectionsWithContext(ctx, "tcp4")
	for _, l := range listeners {
		if ctx.Err() != nil {
			break
		}
		if l.Status != "LISTEN" || (l.Laddr.IP != "127.0.0.1" && l.Laddr.IP != "0.0.0.0") || l.Pid <= 0 {
			continue
		}
		name := strings.ToLower(filepath.Base(procImage(int(l.Pid))))
		if strings.HasPrefix(name, "basalt") {
			native = append(native, int(l.Laddr.Port))
			continue
		}
		for _, prefix := range []string{"python", "uvicorn", "gunicorn", "docker-proxy", "com.docker.backend", "wslrelay", "podman", "rootlessport"} {
			if strings.HasPrefix(name, prefix) {
				ports = append(ports, int(l.Laddr.Port))
				break
			}
		}
	}
	return append(native, ports...)
}

func (e *Executor) basaltPort(ctx context.Context, st *engineState, current int, bin string, force bool) int {
	d := &st.basaltDiscovery
	d.mu.Lock()
	if !force && time.Since(d.checked) < 15*time.Second {
		port := d.port
		d.mu.Unlock()
		if port > 0 {
			return port
		}
		return current
	}
	d.checked = time.Now()
	d.port = 0
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	if unit := basaltUnitName(bin); unit != "" {
		if launch, err := readBasaltLaunch(unit); err == nil && launch.port > 0 {
			current = launch.port
		}
	} else if port, err := strconv.Atoi(os.Getenv("BASALT_PORT")); err == nil && port > 0 && port <= 65535 {
		current = port
	}
	st.mu.Lock()
	ready, prior := st.plat.Runtime.Ready, st.port
	st.mu.Unlock()
	seen := map[int]bool{}
	check := func(port int) bool {
		if port <= 0 || seen[port] || e.reservedPortError(port) != nil || ready == nil {
			return false
		}
		seen[port] = true
		probe, stop := context.WithTimeout(ctx, 300*time.Millisecond)
		defer stop()
		if !e.probe(probe, ready, port) {
			return false
		}
		d.mu.Lock()
		d.port = port
		d.mu.Unlock()
		return true
	}
	for _, p := range []int{current, prior} {
		if check(p) {
			return p
		}
	}
	for _, p := range append(basaltListeners(ctx), 8000, 8080) {
		if check(p) {
			return p
		}
	}
	return current
}
