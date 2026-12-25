package worker

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"strings"

	"workbuddymesh/internal/protocol"
)

// The same binary must run on bare metal and in the scratch image. Read only
// static, non-identifying fields once; /proc/meminfo describes visible RAM.
var machineHeader = func() string {
	m := protocol.Machine{OS: runtime.GOOS, CPUs: runtime.NumCPU(), Mode: "binary"}
	if os.Getenv("MESH_CONTAINER") == "1" {
		m.Mode = "docker"
	}
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		m.Kernel = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		if f := strings.Fields(string(data)); len(f) >= 3 && f[0] == "MemTotal:" && f[2] == "kB" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			m.MemoryMiB = kb / 1024
		}
	}
	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				m.OS = strings.Trim(v, `"'`)
				break
			}
		}
	}
	if _, err := os.Stat("/etc/armbian-release"); err == nil && !strings.Contains(strings.ToLower(m.OS), "armbian") {
		m.OS = "Armbian / " + m.OS
	}
	raw, _ := json.Marshal(m)
	return base64.RawURLEncoding.EncodeToString(raw)
}()
