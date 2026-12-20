// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Estimate once from decoded prompt fields, including tool schemas. Never
// forward prompts for speculative tokenization or keep text in scheduler state.
func promptEstimate(fields ...json.RawMessage) float64 {
	var units int
	for _, field := range fields {
		d := json.NewDecoder(bytes.NewReader(field))
		d.UseNumber()
		for {
			v, err := d.Token()
			if err != nil {
				break
			}
			switch t := v.(type) {
			case string:
				if strings.HasPrefix(t, "data:") && strings.Contains(t, ";base64,") {
					continue
				}
				for _, r := range t {
					switch {
					case r >= 128:
						units += 4
					case r >= '0' && r <= '9':
						units += 2
					default:
						units++
					}
				}
			case json.Delim:
				if t == '{' {
					units += 12
				}
			default:
				units += 4
			}
		}
	}
	return float64(units) / 4
}

func (b routeProfile) prefill(tokens float64) float64 {
	if b.PromptTokensPerSecond <= 0 {
		return 0
	}
	// Measured TTFT already includes the short benchmark prompt.
	return max(0, tokens-b.PromptTokens.Median) / b.PromptTokensPerSecond
}

// Only gateway-owned, undispatched work is movable. Keep the old ticket
// visible while probing. choose swaps the placement under the scheduler lock.
func (p *gatewayPlan) awaitSlot(r *http.Request, deadline time.Time, interval time.Duration, place func(*facade, candidate)) bool {
	for p.claim != nil && p.claim.waiting {
		if !time.Now().Before(deadline) || !waitBeforeRetry(r.Context(), min(interval, time.Until(deadline))) ||
			!time.Now().Before(deadline) || !p.current() {
			return false
		}
		f, c, ok := p.fastest(r)
		if ok {
			place(f, c)
		}
	}
	return r.Context().Err() == nil && time.Now().Before(deadline)
}
