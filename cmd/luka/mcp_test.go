package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// startMCP runs `luka mcp` over in-process pipes, the same bytes a client
// would exchange over stdio, and returns a connected client.
func startMCP(t *testing.T, args ...string) (*mcp.ClientSession, <-chan int, *bytes.Buffer) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		code := run(append([]string{"mcp"}, args...), inR, outW, &stderr)
		_ = outW.Close()
		done <- code
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatalf("connect: %v (stderr: %s)", err, stderr.String())
	}
	return cs, done, &stderr
}

func toolNames(t *testing.T, cs *mcp.ClientSession) int {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return len(res.Tools)
}

// R4.1 and R4.5 over a real stdio-style byte stream.
func TestMCPCommandServesSevenToolsWithWritesEnabled(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	cs, done, stderr := startMCP(t, "--db", db, "--write")
	if v := cs.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("protocol version = %q", v)
	}
	if n := toolNames(t, cs); n != 23 {
		t.Fatalf("%d tools, want 23", n)
	}
	_ = cs.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code %d, stderr: %s", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("luka mcp did not stop when its input closed")
	}
}

// R4.2: read-only is the default.
func TestMCPCommandIsReadOnlyByDefault(t *testing.T) {
	cs, _, _ := startMCP(t, "--db", filepath.Join(t.TempDir(), "luka.db"))
	defer func() { _ = cs.Close() }()
	if n := toolNames(t, cs); n != 9 {
		t.Fatalf("%d tools, want the 9 read tools", n)
	}
}

func TestMCPCommandNeedsAWritableDatabase(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"mcp", "--db", t.TempDir()}, bytes.NewReader(nil), &out, &errOut)
	if code != 1 || errOut.Len() == 0 || out.Len() != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q: errors go to stderr, stdout stays clean", code, out.String(), errOut.String())
	}
}
