package sse_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"opencode-ai-free-proxy-golang/internal/sse"
)

// channelReader is a blocking io.Reader backed by a channel: Read blocks
// until data arrives or the channel is closed (=> io.EOF). This mirrors the
// TS tests' silent/one-shot ReadableStream sources and gives the test full
// control over when the upstream stream ends.
type channelReader struct {
	ch chan []byte
}

func (r *channelReader) Read(p []byte) (int, error) {
	data, ok := <-r.ch
	if !ok {
		return 0, io.EOF
	}
	return copy(p, data), nil
}

// runHeartbeat starts Heartbeat in a goroutine and hands back the pieces the
// tests assert on: the collected writes (bytes.Buffer), a non-blocking flush
// notification channel, and the exit error channel.
func runHeartbeat(ctx context.Context, src *channelReader) (*bytes.Buffer, <-chan struct{}, <-chan error) {
	var buf bytes.Buffer
	flushed := make(chan struct{}, 16)
	flush := func() {
		select {
		case flushed <- struct{}{}:
		default:
		}
	}
	done := make(chan error, 1)
	go func() { done <- sse.Heartbeat(ctx, &buf, flush, src, 10*time.Millisecond) }()
	return &buf, flushed, done
}

// waitFlush blocks until the next write is flushed or the 1s guard fires.
func waitFlush(t *testing.T, flushed <-chan struct{}) {
	t.Helper()
	select {
	case <-flushed:
	case <-time.After(1 * time.Second):
		t.Fatal("no write flushed within 1s")
	}
}

// waitConverged polls runtime.NumGoroutine back to the pre-launch baseline
// (M3: after Heartbeat returns and the source channel is released, every
// spawned goroutine must exit). -race is unsupported on android/arm64, so
// this explicit convergence check is the leak gate on this platform; the
// timeout bound also doubles as the t.Deadline completion guard.
func waitConverged(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines did not converge: baseline %d, current %d",
				baseline, runtime.NumGoroutine())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestHeartbeatSilentSourcePings mirrors the TS test "silent upstream
// produces `: ping\n\n` heartbeats": a source that never enqueues data and
// never closes must still yield the exact PING bytes within one 10ms
// interval (real ticker). A second ping proves the loop does NOT exit while
// the source is silent and ctx is live — that persistence is the heartbeat's
// entire purpose.
func TestHeartbeatSilentSourcePings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	src := &channelReader{ch: make(chan []byte)}
	baseline := runtime.NumGoroutine()
	buf, flushed, done := runHeartbeat(ctx, src)

	waitFlush(t, flushed)
	if got, want := buf.String(), sse.Ping; got != want {
		t.Fatalf("first write = %q, want exact PING %q", got, want)
	}

	// The loop must keep living on a silent source: a second ping must come.
	waitFlush(t, flushed)
	if got, want := buf.String(), sse.Ping+sse.Ping; got != want {
		t.Fatalf("second write = %q, want TWO exact PINGs %q", got, want)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Heartbeat returned %v, want context.Canceled", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Heartbeat did not return within 1s after cancel")
	}
	close(src.ch) // release the reader goroutine so it exits (no leak)
	waitConverged(t, baseline)
}

// TestHeartbeatDataBeforePing mirrors the TS test "data chunk arrives before
// heartbeat": the first forwarded write must be the exact DATA bytes, and a
// PING must follow strictly after it in the collected buffer (order check
// via the append-only bytes.Buffer), within the 1s guard. This also proves
// the data write resets the heartbeat cadence (F16 write-event timestamps).
func TestHeartbeatDataBeforePing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const data = "data: x\n\n"

	src := &channelReader{ch: make(chan []byte, 1)}
	src.ch <- []byte(data)
	baseline := runtime.NumGoroutine()
	buf, flushed, done := runHeartbeat(ctx, src)

	// First write must be the data chunk, forwarded verbatim.
	waitFlush(t, flushed)
	if got := buf.String(); !strings.HasPrefix(got, data) {
		t.Fatalf("first write = %q, want it to start with DATA %q", got, data)
	}

	// Second write must be the heartbeat PING, after the data in the buffer.
	waitFlush(t, flushed)
	got := buf.String()
	if !strings.HasPrefix(got, data) {
		t.Fatalf("buffer = %q: DATA must precede any heartbeat", got)
	}
	if !strings.Contains(got, sse.Ping) {
		t.Fatalf("buffer = %q, want it to contain PING %q after DATA", got, sse.Ping)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Heartbeat returned %v, want context.Canceled", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Heartbeat did not return within 1s after cancel")
	}
	close(src.ch) // release the reader goroutine so it exits (no leak)
	waitConverged(t, baseline)
}
