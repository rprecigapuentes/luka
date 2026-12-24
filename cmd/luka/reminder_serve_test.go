package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// serveEnv prepares a database with one obligation due today (synthetic) and
// the environment of `luka serve` on a free loopback port.
func serveEnv(t *testing.T) {
	t.Helper()
	hash, err := auth.HashPassword("synthetic-password")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "luka.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(db)
	if _, err := svc.RecordObligation(context.Background(), service.ObligationInput{Kind: "one_off", Name: "synthetic rent",
		Amount: "1000", Currency: "COP", DueOn: svc.Today().String(), IdempotencyKey: "serve-test", Source: "cli"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUKA_DB", path)
	t.Setenv("LUKA_PUBLIC_URL", "https://luka.example.test")
	t.Setenv("LUKA_OWNER_PASSWORD_HASH", hash)
	t.Setenv("LUKA_SESSION_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	t.Setenv("LUKA_ADDR", "127.0.0.1:0")
	t.Setenv("LUKA_NTFY_URL", "")
	t.Setenv("LUKA_NTFY_TOKEN", "")
	t.Setenv("LUKA_REMINDER_TIME", "")
}

// startServe runs `luka serve` and returns its stderr and a stop function that
// sends SIGTERM and returns the exit code.
func startServe(t *testing.T) (*lockedBuf, func() int) {
	t.Helper()
	errOut := &lockedBuf{}
	code := make(chan int, 1)
	go func() { code <- run([]string{"serve"}, strings.NewReader(""), io.Discard, errOut) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(errOut.String(), `"msg":"listening"`) {
		if time.Now().After(deadline) {
			t.Fatalf("serve never started; stderr:\n%s", errOut.String())
		}
		select {
		case c := <-code:
			t.Fatalf("serve exited with %d; stderr:\n%s", c, errOut.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	return errOut, func() int {
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		select {
		case c := <-code:
			return c
		case <-time.After(10 * time.Second):
			t.Fatal("serve did not stop on SIGTERM")
			return -1
		}
	}
}

// R33.1, R33.4, R33.6c: with the variables set, `luka serve` starts the
// reminder, which catches up at once because the send time has passed.
func TestServeStartsReminderWhenConfigured(t *testing.T) {
	serveEnv(t)
	got := make(chan string, 4)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Header.Get("Authorization") + "\n" + string(b)
	}))
	defer fake.Close()
	t.Setenv("LUKA_NTFY_URL", fake.URL+"/synthetic-topic")
	t.Setenv("LUKA_NTFY_TOKEN", "tk_synthetic")
	t.Setenv("LUKA_REMINDER_TIME", "00:00")
	errOut, stop := startServe(t)
	select {
	case msg := <-got:
		if !strings.HasPrefix(msg, "Bearer tk_synthetic\n") || !strings.Contains(msg, "synthetic rent") {
			t.Fatalf("message = %q", msg)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("serve never published the reminder; stderr:\n%s", errOut.String())
	}
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr:\n%s", code, errOut.String())
	}
	if strings.Contains(errOut.String(), "tk_synthetic") || strings.Contains(errOut.String(), "synthetic-topic") {
		t.Fatalf("stderr leaks the token or the topic:\n%s", errOut.String())
	}
}

// R33.2, R33.2b: without the variables serve starts, logs once that
// reminders are off and sends nothing.
func TestServeWithoutReminderVariables(t *testing.T) {
	serveEnv(t)
	errOut, stop := startServe(t)
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	n := 0
	for _, l := range strings.Split(errOut.String(), "\n") {
		if strings.Contains(strings.ToLower(l), "reminder") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d log records mention reminders, want 1 (that they are off); stderr:\n%s", n, errOut.String())
	}
}

// R33.3b: a malformed time keeps reminders off and serve running.
func TestServeKeepsServingWithMalformedReminderTime(t *testing.T) {
	serveEnv(t)
	t.Setenv("LUKA_NTFY_URL", "https://ntfy.example.test/synthetic-topic")
	t.Setenv("LUKA_NTFY_TOKEN", "tk_synthetic")
	t.Setenv("LUKA_REMINDER_TIME", "7am")
	errOut, stop := startServe(t)
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if !strings.Contains(errOut.String(), "LUKA_REMINDER_TIME") {
		t.Fatalf("the malformed time was not logged:\n%s", errOut.String())
	}
}
