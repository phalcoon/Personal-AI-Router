// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJobMetrics_FragmentedStreamMeasuresOutputAndReportedTokens(t *testing.T) {
	m := newJobMeter(httptest.NewRequest("POST", "/", nil), time.Now(), "test")
	p := usageParser{sse: true, stream: true}
	send := func(ms int64, frame string) {
		t.Helper()
		for _, c := range []byte("data: " + frame + "\r\n\r\n") {
			p.feed([]byte{c}, m, ms)
		}
	}
	send(1, `{"choices":[{"delta":{"role":"assistant","content":""}}]}`)
	require.Nil(t, m.detail.FirstTokenMS)
	send(15, `{"choices":[{"delta":{"reasoning_content":"private-reasoning"}}]}`)
	send(515, `{"choices":[{"delta":{"content":"private-output","tool_calls":[{"function":{"arguments":"private-tool"}}]}}]}`)
	send(601, `{"usage":{"prompt_tokens":0,"completion_tokens":11,"total_tokens":11,"completion_tokens_details":{"reasoning_tokens":3}}}`)
	send(610, "[DONE]")
	d := m.snapshot("")
	require.NotNil(t, d.FirstTokenMS)
	assert.EqualValues(t, 15, *d.FirstTokenMS)
	require.NotNil(t, d.Input)
	assert.Zero(t, *d.Input)
	require.NotNil(t, d.Output)
	assert.EqualValues(t, 11, *d.Output)
	require.NotNil(t, d.Reasoning)
	assert.EqualValues(t, 3, *d.Reasoning)
	require.NotNil(t, d.Total)
	assert.EqualValues(t, 11, *d.Total)
	require.NotNil(t, d.TokensPerSecond)
	assert.Equal(t, 20.0, *d.TokensPerSecond)
	raw, err := json.Marshal(d)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private-")
	assert.Empty(t, d.ApplicationID)
	assert.Empty(t, d.ClientIP)
}

func TestJobMetrics_ReadsReportedUsageWithoutCountingTransportChunks(t *testing.T) {
	for _, tc := range []struct {
		name, body    string
		input, output int64
	}{
		{"Responses", `{"response":{"usage":{"input_tokens":12,"output_tokens":4,"output_tokens_details":{"reasoning_tokens":0}}}}`, 12, 4},
		{"Messages", `{"message":{"usage":{"input_tokens":17,"output_tokens":0}}}`, 17, 0},
		{"Ollama", `{"response":"ignored","prompt_eval_count":23,"eval_count":8,"eval_duration":2000000000}`, 23, 8},
		{"llama timings", `{"timings":{"prompt_n":24,"predicted_n":8,"predicted_ms":2000}}`, 24, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newJobMeter(httptest.NewRequest("POST", "/", nil), time.Now(), "test")
			res := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body)), StatusCode: 200}
			m.observe(res)
			var result strings.Builder
			_, err := io.CopyBuffer(&result, res.Body, make([]byte, 1))
			require.NoError(t, err)
			require.NoError(t, res.Body.Close())
			assert.Equal(t, tc.body, result.String())
			d := m.snapshot("")
			require.NotNil(t, d.Input)
			require.NotNil(t, d.Output)
			assert.Equal(t, tc.input, *d.Input)
			assert.Equal(t, tc.output, *d.Output)
			assert.Nil(t, d.Total)
			assert.Nil(t, d.FirstTokenMS)
			if d.GenerationMS != nil {
				require.NotNil(t, d.TokensPerSecond)
				assert.Equal(t, 4.0, *d.TokensPerSecond)
			}
		})
	}
}

func TestJobMetrics_UnreportedUsageAndEmbeddedToolDataStayUnknown(t *testing.T) {
	m := newJobMeter(httptest.NewRequest("POST", "/", nil), time.Now(), "test")
	p := usageParser{}
	p.feed([]byte(`{"choices":[{"message":{"content":"{\"usage\":{\"total_tokens\":9}}","tool_calls":[{"usage":{"prompt_tokens":50}}]}}],"usage":{"completion_tokens":-1,"total_tokens":3.5}}`), m, 42)
	d := m.snapshot("")
	require.NotNil(t, d.FirstOutputMS)
	assert.Nil(t, d.Input)
	assert.Nil(t, d.Output)
	assert.Nil(t, d.Total)
	assert.Nil(t, d.TokensPerSecond)
}

func TestGatewayJobMetrics_StreamUsageSurvivesAliasTranslation(t *testing.T) {
	x := newRoutingFixture(t, func(id string, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := io.WriteString(w, "data: "+`{"model":"basalt-native","choices":[{"delta":{"content":"private-output"}}]}`+"\n\ndata: "+`{"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`+"\n\ndata: [DONE]\n\n")
		assert.NoError(t, err)
	})
	res := x.request(t, t.Context(), gatewayChat)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"model":"public"`)
	assert.Contains(t, string(body), "private-output")
	x.check(t, "a")
	jobs := gatewayJobs(t, x.frames, &recRW{})
	require.NotEmpty(t, jobs)
	d := jobs[len(jobs)-1].Detail
	require.NotNil(t, d)
	require.NotNil(t, d.FirstByteMS)
	require.NotNil(t, d.FirstTokenMS)
	assert.GreaterOrEqual(t, *d.FirstTokenMS, *d.FirstByteMS)
	require.NotNil(t, d.Total)
	assert.EqualValues(t, 5, *d.Total)
}
