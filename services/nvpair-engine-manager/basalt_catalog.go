// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var basaltRepoID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}/[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)
var basaltFilename = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,186}\.basalt$`)
var basaltShard = regexp.MustCompile(`(?i)[._-][0-9]{2,}(-of-[0-9]+)?\.basalt$`)

func basaltFile(name string) bool {
	return basaltFilename.MatchString(name) && !strings.Contains(name, "..") && !basaltShard.MatchString(name)
}

func basaltMetadata(ctx context.Context, client *http.Client, base, repo string) (hfModelRow, error) {
	var row hfModelRow
	if !basaltRepoID.MatchString(repo) || strings.Contains(repo, "..") {
		return row, errors.New("invalid Basalt repository")
	}
	ctx, cancel := context.WithTimeout(ctx, catalogHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+repo+"?blobs=true", nil)
	if err != nil {
		return row, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return row, withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return row, fmt.Errorf("Hugging Face model metadata: HTTP %d", resp.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&row); err != nil {
		return row, err
	}
	if row.ID != repo || row.Private || string(row.Gated) != "false" {
		return row, errors.New("expected a public, ungated Basalt repository")
	}
	return row, nil
}

func basaltModels(row hfModelRow) []CatalogModel {
	var models []CatalogModel
	for _, s := range row.Siblings {
		if !basaltFile(s.RFilename) || s.Size <= 8 || !sha256Re.MatchString(s.LFS.SHA256) {
			continue
		}
		id := row.ID + "/" + s.RFilename
		// The file size estimates weight storage only. KV cache and runtime
		// allocations depend on the node's launch settings and context length.
		models = append(models, CatalogModel{ID: id, Name: s.RFilename, Author: strings.Split(row.ID, "/")[0], URL: "https://huggingface.co/" + row.ID, Size: uint64(s.Size), Downloads: row.Downloads, Likes: row.Likes, UpdatedAt: row.LastModified, Tags: row.Tags, Family: fmt.Sprintf("Weights ≈ %.1f GiB before cache", float64(s.Size)/(1<<30))})
	}
	return models
}

func (c *catalogService) basaltCatalog(ctx context.Context, platform, arch, query string) (CatalogResult, error) {
	query, err := catalogQuery(query)
	if err != nil {
		return CatalogResult{}, err
	}
	cache := c.searchCache("basalt:"+query, "Basalt", func(ctx context.Context) ([]CatalogModel, error) {
		search := "basalt"
		q := url.Values{"search": {search}, "full": {"true"}, "limit": {"100"}, "sort": {"downloads"}}
		rows, err := c.fetchHF(ctx, q)
		if err != nil {
			return nil, err
		}
		var repos []string
		for _, r := range rows {
			for _, s := range r.Siblings {
				if basaltFile(s.RFilename) && strings.Contains(strings.ToLower(r.ID+"/"+s.RFilename), strings.ToLower(query)) {
					repos = append(repos, r.ID)
					break
				}
			}
			if len(repos) >= 24 {
				break
			}
		}
		// The listing lacks byte sizes and LFS hashes. Bound the metadata fanout.
		results := make([][]CatalogModel, len(repos))
		var wg sync.WaitGroup
		for worker := 0; worker < 4; worker++ {
			wg.Go(func() {
				for i := worker; i < len(repos); i += 4 {
					if ctx.Err() != nil {
						return
					}
					row, err := basaltMetadata(ctx, c.client, c.endpoint(), repos[i])
					if err == nil {
						results[i] = basaltModels(row)
					}
				}
			})
		}
		wg.Wait()
		models := []CatalogModel{}
		for _, ms := range results {
			models = append(models, ms...)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(repos) > 0 && len(models) == 0 {
			return nil, errors.New("could not verify Basalt model metadata from Hugging Face")
		}
		return models, nil
	})
	models, at, err := cache.get(ctx)
	return CatalogResult{Models: models, Platform: platform, Arch: arch, Query: query, Searchable: true, Source: hfModelsAPI + "?search=basalt", FetchedAt: at.UTC().Format(time.RFC3339)}, err
}
