package lifecycle

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// ShutdownTimeoutMs mirrors the source SHUTDOWN_TIMEOUT_MS backstop.
const ShutdownTimeoutMs = 10_000

// Log messages locked by golden tests; byte-identical to shutdown.ts (the
// first carries the source's leading "\n").
const (
	ShutdownMessage             = "\n[opencode-ai-free-proxy] 收到退出信号，正在优雅关闭…（等待进行中的请求完成）"
	AllConnectionsClosedMessage = "[opencode-ai-free-proxy] 所有连接已关闭，进程退出"
	ForceCloseTimeoutMessageFmt = "[opencode-ai-free-proxy] 优雅关闭超时（%d ms），强制关闭剩余连接"
	ForceClosedMessage          = "[opencode-ai-free-proxy] 已强制关闭，进程退出"
)

// SetupGracefulShutdown handles SIGINT/SIGTERM (first signal only, mirroring
// the source's `stopping` guard): mark(true) so new requests get 503, drain
// in-flight requests via srv.Shutdown, then exit 0. If draining exceeds
// timeout, force-close remaining connections via srv.Close and exit 0.
func SetupGracefulShutdown(srv *http.Server, mark func(bool), timeout time.Duration) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigs // first signal only; later signals are dropped
		fmt.Println(ShutdownMessage)
		mark(true)

		done := make(chan struct{})
		go func() {
			defer close(done)
			// Best-effort drain; the force timer is the backstop.
			_ = srv.Shutdown(context.Background())
		}()

		select {
		case <-done:
			fmt.Println(AllConnectionsClosedMessage)
			os.Exit(0)
		case <-time.After(timeout):
			_ = srv.Close()
			fmt.Printf(ForceCloseTimeoutMessageFmt+"\n", ShutdownTimeoutMs)
			fmt.Println(ForceClosedMessage)
			os.Exit(0)
		}
	}()
}
