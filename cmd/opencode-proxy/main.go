// Command opencode-proxy is the real entrypoint: it loads config.json /
// upstream.json with env overrides (see internal/config), wires the proxy
// handler (internal/server), and starts the HTTP server with startup logs,
// failure classification (port conflict / permission), and graceful
// shutdown wiring.
package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"opencode-ai-free-proxy-golang/internal/config"
	"opencode-ai-free-proxy-golang/internal/lifecycle"
	"opencode-ai-free-proxy-golang/internal/server"
)

// envNames lists the environment-variable keys that override configuration.
// Only variables that are actually set (os.LookupEnv ok) become candidates:
// an unset key counts as undefined, an empty-string value as defined.
var envNames = []string{
	"PORT",
	"HOST",
	"API_KEY",
	"MAX_BODY_SIZE_MB",
	"MODELS_CACHE_TTL_MS",
	"IDLE_TIMEOUT_SECONDS",
	"HEARTBEAT_INTERVAL_MS",
	"ZEN_AUTH_TOKEN",
	"CHAT_URL",
	"MODELS_URL",
}

func collectEnv() map[string]string {
	env := make(map[string]string, len(envNames))
	for _, name := range envNames {
		if v, ok := os.LookupEnv(name); ok {
			env[name] = v
		}
	}
	return env
}

func main() {
	local, upstream, err := config.LoadConfig(config.LoadOptions{
		LocalPath:    "config.json",
		UpstreamPath: "upstream.json",
		Env:          collectEnv(),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "[opencode-ai-free-proxy] 启动失败: "+err.Error())
		os.Exit(1)
	}

	srv := server.NewServer(local, upstream)

	// D14: only IdleTimeout is wired (request gaps, SSE-safe); read/write
	// timeouts stay 0 so streaming responses never get cut mid-flight.
	var idleTimeout time.Duration
	if local.IdleTimeoutSeconds > 0 {
		idleTimeout = time.Duration(local.IdleTimeoutSeconds) * time.Second
	}
	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(local.Host, strconv.Itoa(local.Port)),
		Handler:           srv,
		IdleTimeout:       idleTimeout,
		ReadTimeout:       0,
		ReadHeaderTimeout: 0,
		WriteTimeout:      0,
	}

	// Startup log lines.
	fmt.Printf("[opencode-ai-free-proxy] listening on http://%s:%d\n", local.Host, local.Port)
	fmt.Printf("  max body: %d MB\n", local.MaxBodySizeMb)
	if local.ApiKey != "" {
		fmt.Println("  auth:     enabled (API_KEY / config.json apiKey)")
	} else {
		fmt.Println("  auth:     disabled (no apiKey set)")
	}

	// Bind failures arrive on the channel; a successful start keeps the
	// goroutine blocked until Shutdown makes ListenAndServe return
	// http.ErrServerClosed.
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.ListenAndServe() }()

	lifecycle.SetupGracefulShutdown(httpSrv, srv.SetShuttingDown, 10*time.Second)

	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		// Failure classification for port conflicts and permission errors.
		fmt.Fprintln(os.Stderr, "[opencode-ai-free-proxy] 启动失败: "+err.Error())
		switch {
		case lifecycle.IsPortConflict(err):
			fmt.Fprint(os.Stderr, lifecycle.PrintPortConflictHelp(
				local.Port, lifecycle.FindPortOccupants(local.Port)))
		case lifecycle.IsPermissionError(err):
			// EACCES hint for privileged ports.
			fmt.Fprintln(os.Stderr, "")
			fmt.Fprintf(os.Stderr, "  提示：绑定端口 %d 需要管理员/root 权限（1024 以下端口）。\n", local.Port)
			fmt.Fprintln(os.Stderr, "  解决办法：以管理员/root 身份运行，或改用 1024 以上的端口。")
			fmt.Fprintln(os.Stderr, "")
		}
		os.Exit(1)
	}

	// Graceful shutdown owns the exit: the lifecycle goroutine prints the
	// final connection-drained log and os.Exit(0) itself. Main must not
	// return early (which would cut the drain log off), so it waits here.
	select {}
}
