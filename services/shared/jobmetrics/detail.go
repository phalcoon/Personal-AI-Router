// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package jobmetrics is the closed metadata contract for Jobs. No request
// fields, upstream messages, headers or opaque extension maps belong here.
package jobmetrics

import (
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"nvpair-shared/engines"
)

type Detail struct {
	RequestID       string    `json:"requestId"`
	ApplicationID   string    `json:"applicationId,omitempty"`
	Application     string    `json:"application,omitempty"`
	KeyID           string    `json:"keyId,omitempty"`
	ClientIP        string    `json:"clientIp,omitempty"`
	PublicID        string    `json:"publicId,omitempty"`
	Attempts        []Attempt `json:"attempts,omitempty"`
	ElapsedMS       int64     `json:"elapsedMs"`
	FirstByteMS     *int64    `json:"firstByteMs,omitempty"`
	FirstOutputMS   *int64    `json:"firstOutputMs,omitempty"`
	FirstTokenMS    *int64    `json:"firstTokenMs,omitempty"`
	GenerationMS    *int64    `json:"generationMs,omitempty"`
	TokensPerSecond *float64  `json:"tokensPerSecond,omitempty"`
	Input           *int64    `json:"inputTokens,omitempty"`
	Output          *int64    `json:"outputTokens,omitempty"`
	Total           *int64    `json:"totalTokens,omitempty"`
	Reasoning       *int64    `json:"reasoningTokens,omitempty"`
}

type Attempt struct {
	Number    int    `json:"number"`
	Engine    string `json:"engine"`
	Model     string `json:"model"`
	Node      string `json:"node"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   int64  `json:"endedAt,omitempty"`
	Outcome   string `json:"outcome"`
	HTTP      int    `json:"http,omitempty"`
	Code      string `json:"code,omitempty"`
}

// Keep locally defined failure categories and numeric HTTP status only.
// Older senders may include arbitrary backend messages in this field.
func SafeFailure(s string) string {
	switch s {
	case "", "request failed", "request timed out", "request cancelled",
		"client disconnected before completion", "request cancelled before completion",
		"target node left discovery mid-request", "every dispatch attempt failed",
		"no node advertising the requested model became available before the retry deadline",
		"the retry deadline passed while dispatch attempts were still failing":
		return s
	}
	if code, ok := strings.CutPrefix(s, "upstream returned HTTP "); ok && len(code) == 3 {
		if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
			return s
		}
	}
	if strings.HasPrefix(s, "client connection lost") {
		return "client connection lost"
	}
	return "request failed"
}

// IdentityEngine returns the engine component of the workload catalog key.
// Managed requests use a 128-bit request ID across all attempts, so engine
// is placement metadata. Native facade counters are decimal uint64s (at
// most 20 digits) and must remain separated by engine. Do not rely on
// optional detail, which can be stripped from a lifecycle update.
func IdentityEngine(engine, runID, requestID string) string {
	if runID != "" && id(requestID) {
		return ""
	}
	return engine
}

func id(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func label(s string) bool {
	return len(s) <= 256 && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.Contains(s, "pair_")
}

// Clean rejects invalid extension fields without discarding a legacy job.
func (d *Detail) Clean() *Detail {
	if d == nil || !id(d.RequestID) || !label(d.PublicID) || len(d.Attempts) > 32 || d.ElapsedMS < 0 {
		return nil
	}
	if d.ApplicationID != "" {
		if !id(d.ApplicationID) || !id(d.KeyID) || !label(d.Application) || d.Application == "" {
			return nil
		}
	} else {
		d.Application = ""
		d.KeyID = ""
		d.ClientIP = ""
	}
	if addr, err := netip.ParseAddr(d.ClientIP); err != nil || addr.Zone() != "" {
		d.ClientIP = ""
	}
	for i, a := range d.Attempts {
		if a.Number != i+1 || !label(a.Node) || !label(a.Model) || a.Model == "" || a.Node == "" || a.HTTP < 0 || a.HTTP > 599 {
			return nil
		}
		if _, ok := engines.ByName(a.Engine); !ok {
			return nil
		}
		switch a.Outcome {
		case "active", "retry", "completed", "failed", "cancelled":
		default:
			return nil
		}
		switch a.Code {
		case "", "http", "transport", "timeout", "disconnected", "cancelled", "interrupted":
		default:
			return nil
		}
	}
	for _, v := range []*int64{d.FirstByteMS, d.FirstTokenMS, d.FirstOutputMS, d.GenerationMS, d.Input, d.Output, d.Total, d.Reasoning} {
		if v != nil && (*v < 0 || *v > 1<<53-1) {
			return nil
		}
	}
	if d.TokensPerSecond != nil && *d.TokensPerSecond < 0 {
		return nil
	}
	return d
}
