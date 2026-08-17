package lifecycle_test

// Golden tests: expected strings are baked as literal constants, byte-exact.
// Tests never read the source at runtime (D16 verbatim fidelity).

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"

	"opencode-ai-free-proxy-golang/internal/lifecycle"
)

// goldenHelpWithOccupants: PrintPortConflictHelp(8080, two occupants),
// unix branch. Ends with "\n\n".
const goldenHelpWithOccupants = "\n  端口 8080 已被占用，无法启动服务器。\n\n  占用进程：\n    PID 123 (node)  TCP 8080 (LISTEN)\n    PID 456 (chrome)  TCP 8080 (LISTEN)\n\n  解决办法（任选其一）：\n    1. 终止占用进程：    kill 123\n    2. 更换端口：修改 config.json 的 \"port\" 字段，或用环境变量覆盖：\n         PORT=8081 ./opencode-proxy\n    3. 若占用者是你之前启动的代理实例，先停掉它再重启本服务\n\n"

// goldenHelpEmpty: PrintPortConflictHelp(8080, nil), unix fallback branch.
const goldenHelpEmpty = "\n  端口 8080 已被占用，无法启动服务器。\n\n  未能自动检测到占用进程，可手动排查：\n    lsof -nP -iTCP:8080 -sTCP:LISTEN   # 或 ss -ltnp | grep :8080\n\n  解决办法：\n    1. 手动终止占用端口的进程；或\n    2. 更换端口：修改 config.json 的 \"port\" 字段，或用环境变量 PORT 覆盖，如\n         PORT=8081 ./opencode-proxy\n\n"

// goldenHelpEmptyName: one occupant with empty Name/Detail locks the
// `    PID 999  ` line shape (pid + no name + two spaces + empty detail).
const goldenHelpEmptyName = "\n  端口 8080 已被占用，无法启动服务器。\n\n  占用进程：\n    PID 999  \n\n  解决办法（任选其一）：\n    1. 终止占用进程：    kill 999\n    2. 更换端口：修改 config.json 的 \"port\" 字段，或用环境变量覆盖：\n         PORT=8081 ./opencode-proxy\n    3. 若占用者是你之前启动的代理实例，先停掉它再重启本服务\n\n"

// Shutdown message constants byte-exact; the first keeps a leading "\n".
const (
	goldenShutdownMessage        = "\n[opencode-ai-free-proxy] 收到退出信号，正在优雅关闭…（等待进行中的请求完成）"
	goldenAllClosed              = "[opencode-ai-free-proxy] 所有连接已关闭，进程退出"
	goldenForceCloseTimeoutFmt   = "[opencode-ai-free-proxy] 优雅关闭超时（%d ms），强制关闭剩余连接"
	goldenForceClosed            = "[opencode-ai-free-proxy] 已强制关闭，进程退出"
	goldenForceCloseTimeout10000 = "[opencode-ai-free-proxy] 优雅关闭超时（10000 ms），强制关闭剩余连接"
)

func TestPrintPortConflictHelpGolden(t *testing.T) {
	got := lifecycle.PrintPortConflictHelp(8080, []lifecycle.Occupant{
		{PID: "123", Name: "node", Detail: "TCP 8080 (LISTEN)"},
		{PID: "456", Name: "chrome", Detail: "TCP 8080 (LISTEN)"},
	})
	if got != goldenHelpWithOccupants {
		t.Errorf("help with occupants mismatch:\n got: %q\nwant: %q", got, goldenHelpWithOccupants)
	}

	got = lifecycle.PrintPortConflictHelp(8080, nil)
	if got != goldenHelpEmpty {
		t.Errorf("help with no occupants mismatch:\n got: %q\nwant: %q", got, goldenHelpEmpty)
	}

	got = lifecycle.PrintPortConflictHelp(8080, []lifecycle.Occupant{{PID: "999"}})
	if got != goldenHelpEmptyName {
		t.Errorf("help with empty-name occupant mismatch:\n got: %q\nwant: %q", got, goldenHelpEmptyName)
	}
}

func TestShutdownMessageConstantsGolden(t *testing.T) {
	if lifecycle.ShutdownMessage != goldenShutdownMessage {
		t.Errorf("ShutdownMessage = %q, want %q", lifecycle.ShutdownMessage, goldenShutdownMessage)
	}
	if lifecycle.AllConnectionsClosedMessage != goldenAllClosed {
		t.Errorf("AllConnectionsClosedMessage = %q, want %q", lifecycle.AllConnectionsClosedMessage, goldenAllClosed)
	}
	if lifecycle.ForceCloseTimeoutMessageFmt != goldenForceCloseTimeoutFmt {
		t.Errorf("ForceCloseTimeoutMessageFmt = %q, want %q", lifecycle.ForceCloseTimeoutMessageFmt, goldenForceCloseTimeoutFmt)
	}
	if lifecycle.ForceClosedMessage != goldenForceClosed {
		t.Errorf("ForceClosedMessage = %q, want %q", lifecycle.ForceClosedMessage, goldenForceClosed)
	}
	if lifecycle.ShutdownTimeoutMs != 10000 {
		t.Errorf("ShutdownTimeoutMs = %d, want 10000", lifecycle.ShutdownTimeoutMs)
	}
	if got := fmt.Sprintf(lifecycle.ForceCloseTimeoutMessageFmt, lifecycle.ShutdownTimeoutMs); got != goldenForceCloseTimeout10000 {
		t.Errorf("interpolated timeout message = %q, want %q", got, goldenForceCloseTimeout10000)
	}
}

// conflictOpErrChain builds the classic *net.OpError -> *os.SyscallError ->
// syscall.Errno chain produced by a failed net.Listen.
func conflictOpErrChain() error {
	return &net.OpError{
		Op:  "listen",
		Net: "tcp",
		Addr: &net.TCPAddr{
			IP:   net.IPv4(127, 0, 0, 1),
			Port: 8080,
		},
		Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE},
	}
}

func TestIsPortConflict(t *testing.T) {
	// Real double-bind: gives the genuine runtime error chain (F6).
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, realBindErr := net.Listen("tcp", l.Addr().String())

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil error", nil, false},
		{"unknown error", errors.New("boom"), false},
		{"EADDRINUSE errno", syscall.Errno(syscall.EADDRINUSE), true},
		{"op error syscall chain", conflictOpErrChain(), true},
		{"real double bind chain", realBindErr, true},
		{"address already in use text", errors.New("listen tcp 127.0.0.1:8080: bind: address already in use"), true},
		{"in use text", errors.New("port 8080 is in use"), true},
		{"EACCES errno is not conflict", syscall.Errno(syscall.EACCES), false},
		{"permission denied text is not conflict", errors.New("bind: permission denied"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := lifecycle.IsPortConflict(tc.err); got != tc.want {
				t.Errorf("IsPortConflict(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsPermissionError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil error", nil, false},
		{"unknown error", errors.New("boom"), false},
		{"EACCES errno", syscall.Errno(syscall.EACCES), true},
		{"permission denied text", errors.New("listen tcp :80: bind: permission denied"), true},
		{"EADDRINUSE errno is not permission", syscall.Errno(syscall.EADDRINUSE), false},
		{"address already in use text is not permission", errors.New("bind: address already in use"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := lifecycle.IsPermissionError(tc.err); got != tc.want {
				t.Errorf("IsPermissionError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestParseLsofOutput(t *testing.T) {
	fixture := []byte("p123\ncnode\nnTCP *:8080 (LISTEN)\np456\ncchrome\nnTCP *:8080 (LISTEN)\np0\ncskip\nnTCP *:9999 (LISTEN)\nnTCP *:1 (LISTEN)\n")
	got := lifecycle.ParseLsofOutput(fixture)
	want := []lifecycle.Occupant{
		{PID: "123", Name: "node", Detail: "TCP *:8080 (LISTEN)"},
		{PID: "456", Name: "chrome", Detail: "TCP *:8080 (LISTEN)"},
	}
	if len(got) != len(want) {
		t.Fatalf("parseLsofOutput len = %d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("occupant[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseLsofOutputEmptyAndGarbage(t *testing.T) {
	if got := lifecycle.ParseLsofOutput(nil); len(got) != 0 {
		t.Errorf("parseLsofOutput(nil) = %v, want empty", got)
	}
	if got := lifecycle.ParseLsofOutput([]byte("garbage\nno prefixes\n")); len(got) != 0 {
		t.Errorf("parseLsofOutput(garbage) = %v, want empty", got)
	}
	if got := lifecycle.ParseLsofOutput([]byte("p123\ncnode\n")); len(got) != 0 {
		t.Errorf("parseLsofOutput(no n line) = %v, want empty", got)
	}
}

func TestParseLsofOutputDedup(t *testing.T) {
	// lsof reports one entry per open file: same pid+name repeated.
	fixture := []byte("p123\ncnode\nnTCP *:8080 (LISTEN)\np123\ncnode\nnTCP *:8080 (LISTEN)\np123\ncnode\nnTCP *:8081 (LISTEN)\np456\ncchrome\nnTCP *:8080 (LISTEN)\n")
	got := lifecycle.DedupOccupants(lifecycle.ParseLsofOutput(fixture))
	if len(got) != 2 {
		t.Fatalf("dedup len = %d, want 2 (%v)", len(got), got)
	}
	if got[0] != (lifecycle.Occupant{PID: "123", Name: "node", Detail: "TCP *:8080 (LISTEN)"}) {
		t.Errorf("dedup[0] = %+v, want first occurrence kept", got[0])
	}
	if got[1] != (lifecycle.Occupant{PID: "456", Name: "chrome", Detail: "TCP *:8080 (LISTEN)"}) {
		t.Errorf("dedup[1] = %+v", got[1])
	}
}

func TestParseFuserOutput(t *testing.T) {
	if got := lifecycle.ParseFuserOutput([]byte("8081 8082\n")); len(got) != 2 {
		t.Errorf("parseFuserOutput basic = %v, want 2", got)
	}
	got := lifecycle.ParseFuserOutput([]byte("  8080  8080  8081 \n"))
	if len(got) != 2 {
		t.Errorf("parseFuserOutput dedup = %v, want 2", got)
	}
	if got := lifecycle.ParseFuserOutput(nil); len(got) != 0 {
		t.Errorf("parseFuserOutput(nil) = %v, want empty", got)
	}
	if got := lifecycle.ParseFuserOutput([]byte("no digits here")); len(got) != 0 {
		t.Errorf("parseFuserOutput(no digits) = %v, want empty", got)
	}
}

func TestDedupOccupantsEmpty(t *testing.T) {
	if got := lifecycle.DedupOccupants(nil); len(got) != 0 {
		t.Errorf("dedupOccupants(nil) = %v, want empty", got)
	}
	if got := lifecycle.DedupOccupants([]lifecycle.Occupant{}); len(got) != 0 {
		t.Errorf("dedupOccupants(empty) = %v, want empty", got)
	}
}
