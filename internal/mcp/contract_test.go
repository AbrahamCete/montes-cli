package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func handshakeLines() []string {
	return []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
}

func callLine(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

// slowReader drains steadily, but takes longer than one progress window per frame.
type slowReader struct {
	delay time.Duration
	limit int
	total int
}

func (w *slowReader) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += w.limit {
		time.Sleep(w.delay)
	}
	w.total += len(p)
	return len(p), nil
}

func TestSteadySlowReaderIsNotCutOff(t *testing.T) {
	m := newMockIEPNB(t)
	m.searchOut = collection(forestLayer, `{"monte":"`+strings.Repeat("A", 1<<20)+`"}`)
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 250 * time.Millisecond
	out := &slowReader{delay: 20 * time.Millisecond, limit: 32 << 10}
	in := strings.Join(append(handshakeLines(), callLine(2, "montes_search_forests", `{}`)), "\n") + "\n"
	if err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(in), out, opts); err != nil {
		t.Fatalf("steady reader cut off after %d bytes: %v", out.total, err)
	}
	if out.total < 1<<20 {
		t.Fatalf("wrote %d bytes, want the full frame", out.total)
	}
}

func TestEOFDrainCoversToolTimeout(t *testing.T) {
	opts := defaultServeOptions()
	if opts.eofDrainTimeout <= opts.toolTimeout {
		t.Fatalf("EOF drain %v does not cover tool timeout %v", opts.eofDrainTimeout, opts.toolTimeout)
	}
}

func TestExactCoordinatesReachTheFilter(t *testing.T) {
	m := newMockIEPNB(t)
	m.searchOut = collection("ifn4:ifn4parc_procesados", `{}`)
	lines := append(handshakeLines(), callLine(2, "montes_search_inventory", `{"lat":40.8,"lon":-3.97,"radius_m":1500}`))
	if resps, err := runMCP(t, m, defaultServeOptions(), lines...); err != nil || byID(resps, "2").Error != nil {
		t.Fatalf("resps = %+v, err = %v", resps, err)
	}
	if want := "BBOX(geom,-3.9877785,40.7864925,-3.9522215,40.8135075,'CRS:84')"; m.lastCQL != want {
		t.Errorf("cql = %s", m.lastCQL)
	}
}

func TestCodeMissIsAToolError(t *testing.T) {
	m := newMockIEPNB(t)
	m.searchOut = `{"type":"FeatureCollection","features":[],"numberMatched":0,"numberReturned":0}`
	resp := handleToolCall(context.Background(), m.client(), json.RawMessage(`1`), json.RawMessage(`{"name":"montes_search_forests","arguments":{"code":"UPES1200039"}}`), 0)
	res, ok := resp.Result.(toolCallResult)
	if !ok || !res.IsError || !strings.Contains(res.Content[0].Text, `"not_found"`) {
		t.Fatalf("response = %+v", resp)
	}
}

func TestSchemasAreClosedAndInScope(t *testing.T) {
	for _, tool := range listTools() {
		if tool.InputSchema["additionalProperties"] != false {
			t.Errorf("%s accepts unknown properties", tool.Name)
		}
		props := tool.InputSchema["properties"].(map[string]any)
		for _, shared := range []string{"code", "lat", "lon", "radius_m", "limit", "offset"} {
			if props[shared] == nil {
				t.Errorf("%s misses %s", tool.Name, shared)
			}
		}
		for name, p := range props {
			if p.(map[string]any)["description"] == nil {
				t.Errorf("%s.%s has no description", tool.Name, name)
			}
		}
	}
}

func TestHandshakeRequiresClientIdentityAndCapabilities(t *testing.T) {
	bad := []string{
		`{"protocolVersion":"2025-06-18","clientInfo":{"name":"a","version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"a"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":" ","version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":[],"clientInfo":{"name":"a","version":"1"}}`,
	}
	var lines []string
	for i, params := range bad {
		lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"initialize","params":%s}`, i+1, params))
	}
	resps, err := runMCP(t, newMockIEPNB(t), defaultServeOptions(), lines...)
	if err != nil {
		t.Fatal(err)
	}
	for i, params := range bad {
		if r := byID(resps, fmt.Sprint(i+1)); r == nil || r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("%s: %+v", params, r)
		}
	}
}

// TestInboundFrameCapExcludesNewline checks the reader at the exact 2 MiB boundary. The
// smaller ingress budget rejects both frames, so the reported reason tells them apart.
func TestInboundFrameCapExcludesNewline(t *testing.T) {
	for size, want := range map[int]string{maxFrameBytes: "ingress queue budget", maxFrameBytes + 1: "byte limit"} {
		for _, eol := range []string{"\n", "\r\n", ""} {
			iq := newIngressQueue()
			readFramesIntoQueue(context.Background(), strings.NewReader(strings.Repeat(" ", size)+eol), iq, nil)
			if ev, ok, _ := iq.pop(context.Background()); !ok || !ev.tooLarge || !strings.Contains(ev.reason, want) {
				t.Errorf("size %d eol %q: reason = %q, want %q", size, eol, ev.reason, want)
			}
		}
	}
}

func TestIngressQueueHasNoEmptyQueueBypass(t *testing.T) {
	iq := newIngressQueue()
	if ok, err := iq.push(context.Background(), readEvent{line: make([]byte, maxIngressFrameBytes+1)}); ok || !errors.Is(err, errIngressQueueLimit) {
		t.Fatalf("oversized event accepted by an empty queue: %v, %v", ok, err)
	}
	if ok, err := iq.push(context.Background(), readEvent{line: make([]byte, maxIngressFrameBytes)}); !ok || err != nil {
		t.Fatalf("event at the budget rejected: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if ok, _ := iq.push(ctx, readEvent{line: []byte("x")}); ok {
		t.Fatal("queue accepted an event over its byte budget")
	}
}

// blockedWriter never completes a write until released.
type blockedWriter struct{ release chan struct{} }

func (w blockedWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

func TestBlockedStdoutEndsTheServer(t *testing.T) {
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 50 * time.Millisecond
	w := blockedWriter{release: make(chan struct{})}
	defer close(w.release)
	inR, inW := io.Pipe()
	defer inW.Close()
	done := make(chan error, 1)
	go func() { done <- serveStdio(context.Background(), newMockIEPNB(t).client(), "0.1.0", inR, w, opts) }()
	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n")
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server hung on a blocked stdout")
	}
}

func TestBlockedStdoutAfterEOFEndsTheServerPromptly(t *testing.T) {
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 50 * time.Millisecond
	w := blockedWriter{release: make(chan struct{})}
	defer close(w.release)
	done := make(chan error, 1)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	go func() { done <- serveStdio(context.Background(), newMockIEPNB(t).client(), "0.1.0", in, w, opts) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server waited for the whole EOF drain")
	}
}

// TestWorkerTimeoutAfterEOFStillFlushes cancels a stuck tool call at the end of the drain. That
// cancellation is not a write failure, so output still being written must be flushed.
func TestWorkerTimeoutAfterEOFStillFlushes(t *testing.T) {
	m := newMockIEPNB(t)
	m.blocked, m.blockCh = make(chan struct{}, 1), make(chan struct{})
	defer close(m.blockCh)
	opts := defaultServeOptions()
	opts.eofDrainTimeout, opts.writeShutdownTimeout = 100*time.Millisecond, 5*time.Second
	w := &gatedWriter{gate: make(chan struct{})}
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + initParamsJSON("2025-06-18") + `}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"montes_search_forests","arguments":{}}}
`)
	time.AfterFunc(700*time.Millisecond, func() { close(w.gate) })
	err := serveStdio(context.Background(), m.client(), "0.1.0", in, w, opts)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if byID(parseResponses(t, w.buf.Bytes()), "1") == nil {
		t.Errorf("the pending reply was lost: %q", w.buf.String())
	}
}

func TestInventoryToolSaysUnitsAreInferred(t *testing.T) {
	for _, tool := range listTools() {
		if got := strings.Contains(tool.Description, "units are inferred"); got != (tool.Name == "montes_search_inventory") {
			t.Errorf("%s mentions inferred units = %v", tool.Name, got)
		}
	}
}

// gatedWriter blocks its first write until the gate opens.
type gatedWriter struct {
	gate chan struct{}
	buf  bytes.Buffer
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	<-w.gate
	return w.buf.Write(p)
}

// TestIDStaysReservedUntilWritten reuses an id while its reply is still being written. The
// tool call after it reaches the mock only once the server has handled the reuse.
func TestIDStaysReservedUntilWritten(t *testing.T) {
	m := newMockIEPNB(t)
	m.blocked, m.blockCh = make(chan struct{}, 1), make(chan struct{})
	close(m.blockCh)
	out := &gatedWriter{gate: make(chan struct{})}
	lines := append(handshakeLines(), `{"jsonrpc":"2.0","id":1,"method":"ping"}`, callLine(2, "montes_search_forests", `{}`))
	done := make(chan error, 1)
	go func() {
		done <- serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(strings.Join(lines, "\n")+"\n"), out, defaultServeOptions())
	}()
	select {
	case <-m.blocked:
	case <-time.After(4 * time.Second):
		t.Fatal("tool call did not start")
	}
	close(out.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	resps := parseResponses(t, out.buf.Bytes())
	if len(resps) != 3 {
		t.Fatalf("responses = %+v", resps)
	}
	if r := resps[1]; string(r.ID) != "null" || r.Error == nil || r.Error.Code != -32600 {
		t.Errorf("collision reply = %+v", r)
	}
}
