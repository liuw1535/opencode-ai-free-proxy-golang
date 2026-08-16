// Package sse implements Server-Sent Events helpers for the proxy.
package sse

import (
	"context"
	"io"
	"time"
)

// Ping is the exact heartbeat comment line written when no data has been
// written for one interval. Per the SSE spec, comment lines (starting with
// ':') are ignored by clients while their arrival still keeps the connection
// alive. Must stay byte-identical to the source's ": ping\n\n".
const Ping = ": ping\n\n"

// Heartbeat wraps a raw upstream byte stream with periodic `: ping` comment
// lines, mirroring src/api/sse.ts's withHeartbeat. All writes to dst happen
// from a single goroutine (the main select loop), so dst is never written
// concurrently (F2). Every write — data or ping — is followed by a flush()
// call (F1). The ping time comparison uses write-event timestamps, not tick
// times (F16): a ping is emitted only when the elapsed time since the last
// actual write is >= interval, so a chatty source suppresses heartbeats.
//
// One goroutine reads src and forwards each chunk on chunkCh. It terminates
// when src hits EOF or an error, or when ctx is cancelled. Non-EOF read
// errors are propagated via errCh so the caller's handler terminates (the Go
// equivalent of the TS controller.error path). The goroutine owns closing
// chunkCh (deferred); the main loop never closes it, which rules out the
// send-on-closed-channel race. On ctx.Done the loop stops the ticker, waits
// for no one, and returns ctx.Err(); the reader goroutine converges via its
// ctx-aware send select or via src.Read returning — an HTTP response body
// aborts its Read when the request context is cancelled. Heartbeat never
// exits while src is silent and ctx is live: silent sources keep receiving
// pings at interval cadence (that is the whole point).
func Heartbeat(ctx context.Context, dst io.Writer, flush func(), src io.Reader, interval time.Duration) error {
	chunkCh := make(chan []byte)
	errCh := make(chan error, 1)

	go readLoop(ctx, src, chunkCh, errCh)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	lastWrite := time.Now()

	for {
		select {
		case chunk, ok := <-chunkCh:
			if !ok {
				// src EOF: the upstream stream is done, heartbeat ends.
				return nil
			}
			if _, err := dst.Write(chunk); err != nil {
				return err
			}
			flush()
			lastWrite = time.Now()
		case err := <-errCh:
			// Upstream read failure: terminate the handler (controller.error).
			return err
		case <-ticker.C:
			if time.Since(lastWrite) >= interval {
				if _, err := dst.Write([]byte(Ping)); err != nil {
					return err
				}
				flush()
				lastWrite = time.Now()
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// readLoop copies src into chunkCh until EOF, an error, or ctx cancellation.
// It is the only goroutine that closes chunkCh (deferred), so the main loop's
// receives can distinguish EOF (ok == false) from live chunks. Non-EOF errors
// are handed to the main loop on errCh; both the chunk send and the error
// send select on ctx.Done so a cancelled context never leaves this goroutine
// stuck mid-send.
func readLoop(ctx context.Context, src io.Reader, chunkCh chan<- []byte, errCh chan<- error) {
	defer close(chunkCh)
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			select {
			case chunkCh <- chunk:
			case <-ctx.Done():
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				select {
				case errCh <- err:
				case <-ctx.Done():
				}
			}
			return
		}
	}
}
