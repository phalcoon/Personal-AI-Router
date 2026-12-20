// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	settings "nvpair-shared/enginesettings"
)

const basaltRepo = "jesdga95/basalt"

func basaltAsset(r *githubRelease, platform, arch string) (*Fetch, error) {
	if !semver.IsValid(r.Tag) || semver.Canonical(r.Tag) != r.Tag || semver.Prerelease(r.Tag) != "" || r.Draft || r.Prerelease {
		return nil, errors.New("invalid stable Basalt release")
	}
	if arch == "amd64" {
		arch = "x64"
	}
	ext := ".tar.gz"
	if platform == "windows" {
		ext = ".zip"
	}
	name := "basalt-" + r.Tag + "-" + platform + "-" + arch + ext
	return githubReleaseAssetFetch(r.Assets, name, "https://github.com/"+basaltRepo+"/releases/download/"+r.Tag+"/"+name)
}

func (e *Executor) basaltVersion(ctx context.Context, port int) (string, error) {
	var props struct{ Basalt struct{ Version string } }
	if err := e.readRunningEngineVersion(ctx, port, "/props", &props); err != nil {
		return "", err
	}
	version := "v" + strings.TrimPrefix(props.Basalt.Version, "v")
	if !semver.IsValid(version) {
		return "", errors.New("unrecognized Basalt version")
	}
	return version, nil
}

func (e *Executor) CheckBasaltUpdate(ctx context.Context) (*EngineUpdateInfo, error) {
	return e.checkInstalledEngineUpdate(ctx, "basalt", func(ctx context.Context, st *engineState, s engineUpdateSnapshot) (*EngineUpdateInfo, error) {
		if !s.running {
			return nil, errUpdateCheckDeferred
		}
		current, err := e.basaltVersion(ctx, s.port)
		if err != nil {
			return nil, err
		}
		release, err := e.latestGitHubRelease(ctx, basaltRepo)
		if err != nil {
			return nil, err
		}
		asset, err := basaltAsset(release, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return nil, err
		}
		if semver.Compare(current, release.Tag) >= 0 {
			return nil, nil
		}
		kind := "external"
		if _, _, err := basaltService(st); err == nil {
			kind = "managed"
		}
		return &EngineUpdateInfo{CurrentVersion: current[1:], LatestVersion: release.Tag[1:], InstallType: kind, DownloadURL: asset.URL, ReleaseURL: "https://github.com/" + basaltRepo + "/releases/tag/" + release.Tag}, nil
	})
}

// Refuse to replace a wrapper, container or independent process merely because
// it answers Basalt's API. Recheck service ownership after a long transfer.
func basaltService(st *engineState) (basaltLaunch, int, error) {
	st.mu.Lock()
	unit, port, running := basaltUnitName(st.binPath), st.port, st.running
	st.mu.Unlock()
	if !running || !basaltOwnsPort(unit, port) {
		return basaltLaunch{}, 0, errors.New("Basalt management requires a running, verified user service")
	}
	launch, err := readBasaltLaunch(unit)
	return launch, port, err
}

var errBasaltBusy = errors.New("Basalt is busy. Retry when idle")

func (e *Executor) waitBasaltIdle(ctx context.Context, port int) error {
	for {
		err := e.basaltIdle(ctx, port)
		if !errors.Is(err, errBasaltBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (e *Executor) basaltIdle(ctx context.Context, port int) error {
	var metrics struct {
		Live struct {
			Queued *int
			Slots  struct {
				Active     *int
				QueueDepth int `json:"queue_depth"`
			}
			State string
		}
	}
	if err := e.readRunningEngineVersion(ctx, port, "/metrics", &metrics); err != nil {
		return fmt.Errorf("check Basalt activity: %w", err)
	}
	l := metrics.Live
	if l.Queued == nil || l.Slots.Active == nil {
		return errors.New("cannot verify Basalt queue")
	}
	if *l.Queued != 0 || *l.Slots.Active != 0 || l.Slots.QueueDepth != 0 || l.State == "loading" {
		return errBasaltBusy
	}
	return nil
}

func (e *Executor) basaltIDs(ctx context.Context, port int) ([]string, error) {
	var models struct{ Data []struct{ ID string } }
	if err := e.readRunningEngineVersion(ctx, port, "/v1/models", &models); err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range models.Data {
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return nil, errors.New("Basalt returned no configured models")
	}
	slices.Sort(ids)
	return ids, nil
}

// Called under the lifecycle lock. Rollback uses its own deadline even if
// a remote caller disconnected during the cutover.
func (e *Executor) changeBasalt(ctx context.Context, st *engineState, expected basaltLaunch, port int, apply func() (func() error, error), verify func(context.Context) error) error {
	launch, p, err := basaltService(st)
	if err != nil || port != p || !reflect.DeepEqual(launch, expected) {
		return errors.New("Basalt service changed. Refresh before retrying")
	}
	if err = e.basaltIdle(ctx, port); err != nil {
		return err
	}
	if err = e.doStop(st, "basalt"); err != nil {
		return err
	}
	undo, err := apply()
	if err == nil {
		err = e.doStart(ctx, st, "basalt", startOpts{RequireOwned: true})
		if err == nil {
			err = verify(ctx)
			if err == nil {
				e.emitState("basalt")
				return nil
			}
			err = errors.Join(err, e.doStop(st, "basalt"))
		}
	}
	if undo != nil {
		if restore := undo(); restore != nil {
			return errors.Join(err, fmt.Errorf("restore Basalt: %w", restore))
		}
	}
	retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	return errors.Join(err, e.doStart(retry, st, "basalt", startOpts{RequireOwned: true}))
}

func (e *Executor) UpdateBasalt(ctx context.Context) error {
	return e.withEngineUpdate(ctx, "basalt", func(ctx context.Context, st *engineState) error {
		launch, port, err := basaltService(st)
		if err != nil {
			return err
		}
		current, err := e.basaltVersion(ctx, port)
		if err != nil {
			return err
		}
		r, err := e.latestGitHubRelease(ctx, basaltRepo)
		if err != nil {
			return err
		}
		asset, err := basaltAsset(r, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return err
		}
		if semver.Compare(current, r.Tag) >= 0 {
			return nil
		}
		st.mu.Lock()
		offer := st.update
		st.mu.Unlock()
		if offer == nil || "v"+offer.LatestVersion != r.Tag || "v"+offer.CurrentVersion != current {
			return errUpdateOfferChanged
		}
		if err = e.waitBasaltIdle(ctx, port); err != nil {
			return err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		base := filepath.Join(home, ".local/share/nvpair/basalt")
		if !basaltPath.MatchString(base) {
			return errors.New("unsupported Basalt release path")
		}
		if err = os.MkdirAll(base, 0700); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(base, r.Tag+"-")
		if err != nil {
			return err
		}
		target := filepath.Join(dir, "release")
		if err = e.prepareBasalt(ctx, st, *asset, target, &launch); err != nil {
			os.Remove(dir)
			return err
		}
		if err = e.waitBasaltIdle(ctx, port); err != nil {
			return err
		}
		ids, err := e.basaltIDs(ctx, port)
		if err != nil {
			return err
		}
		next := launch
		next.fixed = []string{filepath.Join(target, "bin/basalt"), "serve"}
		for i := 2; i < len(launch.fixed); i += 2 {
			if launch.fixed[i] != "--python" {
				next.fixed = append(next.fixed, launch.fixed[i:i+2]...)
			}
		}
		next.fixed = append(next.fixed, "--python", filepath.Join(target, ".venv/bin/python"))
		preview := settings.Preview{Args: launch.args}
		preview.Settings.ServerPort = port
		return e.changeBasalt(ctx, st, launch, port, func() (func() error, error) {
			return installBasaltOverride(next, preview)
		}, func(ctx context.Context) error {
			v, err := e.basaltVersion(ctx, port)
			if err != nil {
				return err
			}
			if v != r.Tag {
				return errors.New("new Basalt service reported the wrong version")
			}
			after, err := e.basaltIDs(ctx, port)
			if err != nil {
				return err
			}
			if !slices.Equal(ids, after) {
				return errors.New("updated Basalt changed the model list")
			}
			return nil
		})
	})
}
