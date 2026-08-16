package lifecycle

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Occupant is a process found to be listening on a conflicting port,
// mirroring the source's PortOccupant interface.
type Occupant struct {
	PID    string
	Name   string
	Detail string
}

var (
	conflictRe   = regexp.MustCompile(`(?i)in use|address already in use`)
	permissionRe = regexp.MustCompile(`(?i)permission denied`)
	digitRe      = regexp.MustCompile(`\d+`)
	quotedNameRe = regexp.MustCompile(`"([^"]+)"`)
)

// IsPortConflict reports whether a startup error means "the configured port
// is already in use". Matches source isPortConflict: EADDRINUSE errno (via
// errors.As through the *net.OpError -> *os.SyscallError -> syscall.Errno
// chain) OR the /in use|address already in use/i message regex.
func IsPortConflict(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == syscall.EADDRINUSE {
		return true
	}
	return conflictRe.MatchString(err.Error())
}

// IsPermissionError reports whether a startup error means "we lack permission
// to bind the port". Matches source isPermissionError: EACCES errno OR the
// /permission denied/i message regex.
func IsPermissionError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == syscall.EACCES {
		return true
	}
	return permissionRe.MatchString(err.Error())
}

// parseLsofOutput parses `lsof -Fpc` output: p-prefixed PID lines, c-prefixed
// command lines, n-prefixed name/detail lines. An occupant is emitted when an
// n line follows a valid (positive) PID. Pure function for unit tests.
func parseLsofOutput(data []byte) []Occupant {
	var occupants []Occupant
	var pid int
	var name string
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(strings.TrimSpace(line[1:]))
		case strings.HasPrefix(line, "c"):
			name = line[1:]
		case strings.HasPrefix(line, "n"):
			if pid > 0 {
				occupants = append(occupants, Occupant{PID: strconv.Itoa(pid), Name: name, Detail: line[1:]})
			}
			pid, name = 0, ""
		}
	}
	return occupants
}

// parseFuserOutput parses `fuser <port>/tcp` output: all digit sequences are
// PIDs. Deduplicated like the source's Set. Pure function for unit tests.
func parseFuserOutput(data []byte) []Occupant {
	seen := make(map[string]bool)
	var occupants []Occupant
	for _, pid := range digitRe.FindAllString(string(data), -1) {
		if seen[pid] {
			continue
		}
		seen[pid] = true
		occupants = append(occupants, Occupant{PID: pid})
	}
	return occupants
}

// dedupOccupants removes entries sharing the same PID+Name key, mirroring the
// source's final filter (lsof reports one entry per open file).
func dedupOccupants(occupants []Occupant) []Occupant {
	seen := make(map[string]bool, len(occupants))
	out := make([]Occupant, 0, len(occupants))
	for _, occ := range occupants {
		key := occ.PID + ":" + occ.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, occ)
	}
	return out
}

// FindPortOccupants best-effort detects processes listening on port. Never
// throws: on Windows it runs netstat -ano; on unix it runs lsof and falls
// back to fuser; ANY failure (including Termux lacking both) yields an empty
// slice. Mirrors source findPortOccupants "never throws" (port-diagnostics.ts
// 105-107).
func FindPortOccupants(port int) []Occupant {
	if runtime.GOOS == "windows" {
		return findPortOccupantsWindows(port)
	}

	out, err := exec.Command("lsof", "-nP", "-Fpc", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN").Output()
	if err == nil {
		return dedupOccupants(parseLsofOutput(out))
	}

	fout, err := exec.Command("fuser", fmt.Sprintf("%d/tcp", port)).Output()
	if err != nil {
		return nil
	}
	return dedupOccupants(parseFuserOutput(fout))
}

// findPortOccupantsWindows resolves listeners via `netstat -ano` and image
// names via `tasklist`. Best-effort, never panics.
func findPortOccupantsWindows(port int) []Occupant {
	out, err := exec.Command("netstat", "-ano").Output()
	if err != nil {
		return nil
	}
	portPattern := regexp.MustCompile(fmt.Sprintf(`:%d\s`, port))
	listeningPattern := regexp.MustCompile(`LISTENING\s+(\d+)`)
	seen := make(map[string]bool)
	var pids []string
	for _, line := range strings.Split(string(out), "\n") {
		if !portPattern.MatchString(line) {
			continue
		}
		if m := listeningPattern.FindStringSubmatch(line); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			pids = append(pids, m[1])
		}
	}
	occupants := make([]Occupant, 0, len(pids))
	for _, pid := range pids {
		occupants = append(occupants, Occupant{
			PID:    pid,
			Name:   windowsProcessName(pid),
			Detail: fmt.Sprintf("TCP %d (LISTENING)", port),
		})
	}
	return occupants
}

// windowsProcessName resolves a Windows PID to its image name via tasklist.
// Never throws; returns "" on any failure.
func windowsProcessName(pid string) string {
	out, err := exec.Command("tasklist", "/FO", "CSV", "/NH", "/FI", "PID eq "+pid).Output()
	if err != nil {
		return ""
	}
	if m := quotedNameRe.FindStringSubmatch(string(out)); m != nil {
		return m[1]
	}
	return ""
}

// PrintPortConflictHelp renders the actionable message shown when the
// configured port is already in use. The copy is byte-identical to the
// source's template literal output (D16: the `PORT=… bun start` line stays
// verbatim; the platform-dependent kill/taskkill and lsof/netstat hints use
// runtime.GOOS like the source's process.platform).
func PrintPortConflictHelp(port int, occupants []Occupant) string {
	var b strings.Builder
	b.WriteString("\n")
	fmt.Fprintf(&b, "  端口 %d 已被占用，无法启动服务器。\n", port)
	b.WriteString("\n")

	if len(occupants) > 0 {
		b.WriteString("  占用进程：\n")
		for _, occ := range occupants {
			name := ""
			if occ.Name != "" {
				name = " (" + occ.Name + ")"
			}
			fmt.Fprintf(&b, "    PID %s%s  %s\n", occ.PID, name, occ.Detail)
		}
		b.WriteString("\n")
		b.WriteString("  解决办法（任选其一）：\n")
		if runtime.GOOS == "windows" {
			fmt.Fprintf(&b, "    1. 终止占用进程：    taskkill /PID %s /F\n", occupants[0].PID)
		} else {
			fmt.Fprintf(&b, "    1. 终止占用进程：    kill %s\n", occupants[0].PID)
		}
		b.WriteString("    2. 更换端口：修改 config.json 的 \"port\" 字段，或用环境变量覆盖：\n")
		fmt.Fprintf(&b, "         PORT=%d bun start\n", port+1)
		b.WriteString("    3. 若占用者是你之前启动的代理实例，先停掉它再重启本服务\n")
	} else {
		b.WriteString("  未能自动检测到占用进程，可手动排查：\n")
		if runtime.GOOS == "windows" {
			fmt.Fprintf(&b, "    netstat -ano | findstr :%d\n", port)
		} else {
			fmt.Fprintf(&b, "    lsof -nP -iTCP:%d -sTCP:LISTEN   # 或 ss -ltnp | grep :%d\n", port, port)
		}
		b.WriteString("\n")
		b.WriteString("  解决办法：\n")
		b.WriteString("    1. 手动终止占用端口的进程；或\n")
		b.WriteString("    2. 更换端口：修改 config.json 的 \"port\" 字段，或用环境变量 PORT 覆盖，如\n")
		fmt.Fprintf(&b, "         PORT=%d bun start\n", port+1)
	}
	b.WriteString("\n")
	return b.String()
}
