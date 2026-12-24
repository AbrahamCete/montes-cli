//go:build unix

package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var testBinary string

// TestMain builds the real binary once for the subprocess tests.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "montes-test-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		testBinary = filepath.Join(dir, "montes")
		if out, err := exec.Command("go", "build", "-o", testBinary, ".").CombinedOutput(); err != nil {
			panic(string(out))
		}
		return m.Run()
	}())
}

func command(env string, args ...string) *exec.Cmd {
	cmd := exec.Command(testBinary, args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "MONTES_BASE_URL=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if env != "" {
		cmd.Env = append(cmd.Env, env)
	}
	return cmd
}

// waitExit fails the test when the process outlives the limit or dies from a signal.
func waitExit(t *testing.T, cmd *exec.Cmd, limit time.Duration) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
			t.Fatalf("process was killed by %v instead of exiting", ws.Signal())
		}
		return cmd.ProcessState.ExitCode()
	case <-time.After(limit):
		_ = cmd.Process.Kill()
		t.Fatal("process hung")
		return -1
	}
}

// fullPipe returns a pipe whose buffer has no free byte, so any write to it blocks.
func fullPipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	for _, size := range []int{64 << 10, 1} {
		for {
			if err := w.SetWriteDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(make([]byte, size)); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal(err)
				}
				break
			}
		}
	}
	return r, w
}

func TestInvalidBaseURLFailsClosed(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, value := range []string{"", " \t ", "https://iepnb.gob.es", "http://localhost.evil.example"} {
		for _, args := range [][]string{{"forests"}, {"mcp"}, {"version"}} {
			cmd := command("MONTES_BASE_URL="+value, args...)
			cmd.Env = append(cmd.Env, "HTTP_PROXY="+proxy.URL, "HTTPS_PROXY="+proxy.URL, "NO_PROXY=")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if code := waitExit(t, cmd, 5*time.Second); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "MONTES_BASE_URL") {
				t.Errorf("%q %v: exit = %d, stdout = %q, stderr = %q", value, args, code, stdout.String(), stderr.String())
			}
		}
	}
	if proxied.Load() != 0 {
		t.Error("an invalid override reached the network")
	}
}

func TestInvalidBaseURLWithFullStderrStillExits2(t *testing.T) {
	for _, args := range [][]string{{"forests"}, {"forests", "--human"}, {"mcp"}} {
		_, w := fullPipe(t)
		cmd := command("MONTES_BASE_URL=", args...)
		cmd.Stderr = w
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if code := waitExit(t, cmd, 5*time.Second); code != 2 {
			t.Errorf("%v: exit = %d, want 2", args, code)
		}
	}
}

func TestBrokenStdoutExits1InsteadOfSIGPIPE(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"help"}, {"layers", "--human"}, {"mcp"}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		cmd := command("", args...)
		cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
		cmd.Stdout = w
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err = cmd.Start()
		w.Close()
		if err != nil {
			t.Fatal(err)
		}
		if code := waitExit(t, cmd, 5*time.Second); code != 1 || stderr.Len() == 0 {
			t.Errorf("%v: exit = %d, stderr = %q", args, code, stderr.String())
		}
	}
}

// TestMCPInputEndsWhileStdoutIsFull closes stdin while a reply is stuck in a full pipe. The
// write watchdog fires after 5 seconds, so waiting for the 35-second drain is a defect.
func TestMCPInputEndsWhileStdoutIsFull(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 5-second write watchdog")
	}
	_, w := fullPipe(t)
	cmd := command("", "mcp")
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, 10*time.Second); code != 1 || !strings.Contains(stderr.String(), "stdout write blocked") {
		t.Errorf("exit = %d, stderr = %q", code, stderr.String())
	}
}

// TestSIGTERMWhileStdoutIsFull signals the process after it has fetched data, so its signal
// handler is installed and its only remaining work is a write that can never finish.
func TestSIGTERMWhileStdoutIsFull(t *testing.T) {
	const body = `{"type":"FeatureCollection","features":[],"numberMatched":0,"numberReturned":0}`
	served := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
		served <- struct{}{}
	}))
	defer srv.Close()
	const mcpInput = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"montes_search_forests","arguments":{}}}
`
	for _, tt := range []struct {
		name       string
		args       []string
		fullStderr bool
	}{
		{"json", []string{"forests"}, false},
		{"human", []string{"forests", "--human"}, false},
		{"both streams full", []string{"forests"}, true},
		{"mcp", []string{"mcp"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, w := fullPipe(t)
			cmd := command("MONTES_BASE_URL="+srv.URL, tt.args...)
			cmd.Stdout = w
			if tt.fullStderr {
				_, errPipe := fullPipe(t)
				cmd.Stderr = errPipe
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_, _ = io.WriteString(stdin, mcpInput) // ignored by the other commands
			select {
			case <-served:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("no request arrived")
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			if code := waitExit(t, cmd, 5*time.Second); code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
		})
	}
}
