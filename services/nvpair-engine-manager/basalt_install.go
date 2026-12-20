// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

func basaltRelease(platform, arch string) (Fetch, error) {
	if arch == "amd64" {
		arch = "x64"
	}
	file := "basalt-v0.10.0-" + platform + "-" + arch
	digest := map[string]string{
		"linux-arm64":   "990e5b1fca0d971cc3c59ab9aca50104a191e9641bcc100cc43fb10123e541f7",
		"linux-x64":     "9770620da927d1cb6e6d3e0a5235f04f3cd12d49457ae837060ded0833251392",
		"windows-arm64": "3dd3399f8b31f5cc1193cab0d4f76a9eb32951583da9b654ccdc639f75c884ee",
		"windows-x64":   "4b73a23ae413702caa71bf60c27fcbc089a5cdb1756b135b4dc9d1ab848a19b6",
	}[platform+"-"+arch]
	if digest == "" {
		return Fetch{}, errors.New("no Basalt release for this platform")
	}
	if platform == "windows" {
		file += ".zip"
	} else {
		file += ".tar.gz"
	}
	return Fetch{URL: "https://github.com/jesdga95/basalt/releases/download/v0.10.0/" + file, SHA256: digest}, nil
}

func basaltSupportedGPU(output string) bool {
	for _, capability := range strings.Fields(output) {
		if capability == "12.0" || capability == "12.1" {
			return true
		}
	}
	return false
}

func basaltCommand(ctx context.Context, dir, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	configureSysProcAttr(cmd)
	return cmd
}

// Only extract the pinned archive after download has verified its digest.
func unpackBasalt(ctx context.Context, tar, archive, dir string) (string, error) {
	if err := basaltCommand(ctx, "", tar, "-xf", archive, "-C", dir).Run(); err != nil {
		return "", fmt.Errorf("extract Basalt: %w", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !files[0].IsDir() {
		return "", errors.New("unexpected Basalt archive layout")
	}
	root := filepath.Join(dir, files[0].Name())
	name := "basalt"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, path := range []string{"pyproject.toml", "uv.lock", filepath.Join("bin", name)} {
		if f, err := os.Stat(filepath.Join(root, path)); err != nil || !f.Mode().IsRegular() {
			return "", fmt.Errorf("Basalt archive missing %s", path)
		}
	}
	return root, nil
}

func (e *Executor) installBasalt(ctx context.Context, st *engineState) error {
	release, err := basaltRelease(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	if err := e.prepareBasalt(ctx, st, release, filepath.Join(st.installDir, "release"), nil); err != nil {
		return err
	}
	if ok, err := e.Detect("basalt"); err != nil || !ok {
		return errors.New("Basalt installation could not be verified")
	}
	return nil
}

// The incumbent and PAIR proxies are still listening during staging. Ask the
// OS for an ephemeral loopback port for doctor only. The service's real port
// is checked during startup before committing the update.
func basaltDoctorArgs(launch *basaltLaunch) ([]string, error) {
	args := []string{"doctor"}
	if launch != nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		for i := 2; i+1 < len(launch.fixed); i += 2 {
			if launch.fixed[i] == "--config" {
				args = append(args, "--config", strings.Replace(launch.fixed[i+1], "%h/", home+"/", 1))
			}
		}
		// Use the staged release's own environment, never the old --python.
		args = append(args, launch.args...)
	}
	return append(args, "--host", "127.0.0.1", "--port", "0"), nil
}

func basaltDoctorFailure(output []byte, err error) error {
	// Doctor prints local paths and configuration. Only relay fixed categories.
	for _, line := range strings.Split(strings.ToLower(string(output)), "\n") {
		if !strings.Contains(line, "error:") {
			continue
		}
		for _, key := range []string{"port", "python", "cublas", "driver", "gpu", "cuda", "disk", "config", "model"} {
			if strings.Contains(line, key) {
				return fmt.Errorf("Basalt doctor failed its %s check: %w", key, err)
			}
		}
	}
	return fmt.Errorf("Basalt doctor failed during release validation: %w", err)
}

// A lazy Basalt server reads bin/BUILD.json until the first model starts.
// Some official archives omit it. Only supply missing metadata for a newly
// staged, checksum-verified binary that reports the expected release tag.
func basaltBuildInfo(dir, tag, download string) error {
	tag = strings.TrimSpace(tag)
	if !semver.IsValid(tag) || !strings.HasPrefix(download, "https://github.com/"+basaltRepo+"/releases/download/"+tag+"/") {
		return errors.New("Basalt binary version does not match the downloaded release")
	}
	path := filepath.Join(dir, "bin", "BUILD.json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(map[string]string{"version": strings.TrimPrefix(tag, "v")})
	return errors.Join(err, f.Close())
}

func (e *Executor) prepareBasalt(ctx context.Context, st *engineState, release Fetch, target string, launch *basaltLaunch) error {
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := basaltCommand(probe, "", "nvidia-smi", "--query-gpu=compute_cap", "--format=csv,noheader").Output()
	if err != nil || !basaltSupportedGPU(string(output)) {
		return errors.New("Basalt v0.10 requires an NVIDIA Blackwell GPU (compute capability 12.0 or 12.1) and a CUDA 13 driver. No compatible GPU detected on this node")
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		home, _ := os.UserHomeDir()
		uv, err = exec.LookPath(filepath.Join(home, ".local", "bin", "uv"))
		if err != nil {
			return errors.New("Install uv on this node and retry Basalt installation")
		}
	}
	tar := "/usr/bin/tar"
	if runtime.GOOS == "windows" {
		tar = filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe")
	}
	if _, err := os.Stat(tar); err != nil {
		return errors.New("Basalt setup requires the system tar utility")
	}
	if err := os.MkdirAll(st.installDir, 0700); err != nil {
		return err
	}
	guard, err := lockEngineInstall(st.installDir)
	if err != nil {
		return err
	}
	defer guard.Close()
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return errors.New("Basalt release folder already exists or is inaccessible")
	}
	e.emitInstallProgress("basalt", "downloading", 0)
	archive, err := e.download(ctx, "basalt", &release)
	if err != nil {
		return err
	}
	defer os.Remove(archive)
	e.emitInstallProgress("basalt", "installing", 0)
	tmp, err := os.MkdirTemp(st.installDir, ".setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	source, err := unpackBasalt(ctx, tar, archive, tmp)
	if err != nil {
		return err
	}
	// Virtual environments contain absolute paths. Create one only at its final location.
	if err := os.Rename(source, target); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(target)
		}
	}()
	sync := basaltCommand(ctx, target, uv, "sync", "--frozen")
	sync.Env = append(os.Environ(), "UV_PROJECT_ENVIRONMENT="+filepath.Join(target, ".venv"))
	if err := sync.Run(); err != nil {
		return fmt.Errorf("Basalt dependency setup failed (uv sync): %w", err)
	}
	e.emitInstallProgress("basalt", "installing", 90)
	args, err := basaltDoctorArgs(launch)
	if err != nil {
		return err
	}
	if out, err := basaltCommand(ctx, target, filepath.Join(target, "bin", "basalt"), args...).CombinedOutput(); err != nil {
		return basaltDoctorFailure(out, err)
	}
	version, err := basaltCommand(ctx, target, filepath.Join(target, "bin", "basalt"), "--version").Output()
	if err != nil {
		return fmt.Errorf("verify staged Basalt version: %w", err)
	}
	if err = basaltBuildInfo(target, string(version), release.URL); err != nil {
		return err
	}
	complete = true
	return nil
}
