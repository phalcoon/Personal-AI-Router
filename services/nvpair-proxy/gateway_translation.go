// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// Replace only protocol model fields. Never substitute inside prompts, tool
// schemas, generated text or reasoning. Preserve every other byte verbatim.
func translateModel(raw []byte, name string, envelopes bool) []byte {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' || !json.Valid(raw) {
		return raw
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return raw
	}
	var out bytes.Buffer
	pos := 0
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return raw
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return raw
		}
		var replacement []byte
		switch key {
		case "model":
			if len(v) > 0 && v[0] == '"' {
				replacement, _ = json.Marshal(name)
			}
		case "response", "message":
			if envelopes {
				replacement = translateModel(v, name, false)
			}
		}
		if replacement != nil {
			end := int(d.InputOffset())
			out.Write(raw[pos : end-len(v)])
			out.Write(replacement)
			pos = end
		}
	}
	if pos == 0 {
		return raw
	}
	out.Write(raw[pos:])
	return out.Bytes()
}

type gatewayResponse struct {
	io.ReadCloser
	reader  *bufio.Reader
	name    string
	sse     bool
	pending []byte
	done    error
}

func translateGatewayResponse(resp *http.Response, name string) {
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.Body == nil || resp.ContentLength == 0 || resp.Header.Get("Content-Encoding") != "" || (kind != "" && kind != "text/event-stream" && kind != "application/json" && !strings.HasSuffix(kind, "+json") && kind != "text/plain") {
		return
	}
	resp.Header.Del("Content-Length")
	resp.Header.Del("ETag")
	resp.Header.Del("Content-MD5")
	resp.ContentLength = -1
	resp.Body = &gatewayResponse{ReadCloser: resp.Body, reader: bufio.NewReader(resp.Body), name: name, sse: kind == "text/event-stream"}
}

// Bound memory independently for each event. The next event is never read
// until the current one has been delivered to the reverse proxy.
const gatewayFrameLimit = 64 << 20

var errGatewayFrame = errors.New("gateway response frame exceeds limit")

func (b *gatewayResponse) Read(dst []byte) (int, error) {
	for len(b.pending) == 0 && b.done == nil {
		if b.sse {
			b.pending, b.done = b.event()
		} else {
			raw, err := io.ReadAll(io.LimitReader(b.reader, gatewayFrameLimit+1))
			if len(raw) > gatewayFrameLimit {
				return 0, errGatewayFrame
			}
			b.pending = translateModel(raw, b.name, true)
			b.done = err
			if err == nil {
				b.done = io.EOF
			}
		}
	}
	n := copy(dst, b.pending)
	b.pending = b.pending[n:]
	if n > 0 {
		return n, nil
	}
	return 0, b.done
}

func (b *gatewayResponse) event() ([]byte, error) {
	var frame, data bytes.Buffer
	var spans [][2]int
	var err error
	for {
		var line []byte
		line, err = b.reader.ReadSlice('\n')
		if frame.Len()+len(line) > gatewayFrameLimit {
			return nil, errGatewayFrame
		}
		frame.Write(line)
		if err == bufio.ErrBufferFull {
			continue
		}
		raw := frame.Bytes()
		end := len(raw)
		if end > 0 && raw[end-1] == '\n' {
			end--
		}
		start := bytes.LastIndexByte(raw[:end], '\n') + 1
		if end > start && raw[end-1] == '\r' {
			end--
		}
		if end == start {
			break
		}
		if bytes.HasPrefix(raw[start:end], []byte("data:")) {
			start += 5
			if start < end && raw[start] == ' ' {
				start++
			}
			if len(spans) > 0 {
				data.WriteByte('\n')
			}
			data.Write(raw[start:end])
			spans = append(spans, [2]int{start, end})
		}
		if err != nil {
			break
		}
	}
	if len(spans) == 0 {
		return frame.Bytes(), err
	}
	translated := translateModel(data.Bytes(), b.name, true)
	if bytes.Equal(translated, data.Bytes()) {
		return frame.Bytes(), err
	}
	lines := bytes.Split(translated, []byte{'\n'})
	if len(lines) != len(spans) {
		return frame.Bytes(), err
	}
	var out bytes.Buffer
	pos := 0
	for i, span := range spans {
		out.Write(frame.Bytes()[pos:span[0]])
		out.Write(lines[i])
		pos = span[1]
	}
	out.Write(frame.Bytes()[pos:])
	return out.Bytes(), err
}
