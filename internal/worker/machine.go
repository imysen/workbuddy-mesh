package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"workbuddymesh/internal/protocol"
)

// The same binary must run on bare metal and in the scratch image. Read only
// static, non-identifying fields once; /proc/meminfo describes visible RAM.
var localMachine = func() protocol.Machine {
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
	return m
}()

func machineHeader(egress *protocol.Egress) string {
	m := localMachine
	m.Egress = egress
	raw, _ := json.Marshal(m)
	if len(raw) > 768 && egress != nil { // Keep static metadata within the 1024-byte header budget.
		raw, _ = json.Marshal(localMachine)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Separate client: never send the Mesh client certificate, cookies or account data.
func lookupEgress(ctx context.Context, client *http.Client) *protocol.Egress {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://myip.ipip.net/json", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var result struct {
		Ret  string
		Data struct {
			IP       string
			Location []string
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &result) != nil || result.Ret != "ok" {
		return nil
	}
	e := &protocol.Egress{IP: strings.TrimSpace(result.Data.IP), CheckedAt: time.Now().UTC().Truncate(time.Second)}
	// IPIP: country, province, city, district, ISP. Municipalities often repeat.
	var parts []string
	for i, part := range result.Data.Location {
		part = strings.TrimSpace(part)
		if i == 4 {
			e.ISP = part
			break
		}
		if part != "" && (len(parts) == 0 || parts[len(parts)-1] != part) {
			parts = append(parts, part)
		}
	}
	e.Location = strings.Join(parts, " ")
	if !e.Valid() {
		return nil
	}
	return e
}

func newEgressClient(network string) *http.Client {
	dialer := new(net.Dialer)
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var egressV4, egressV6 = newEgressClient("tcp4"), newEgressClient("tcp6")

func preferredEgress(ctx context.Context, v4, v6 *http.Client) *protocol.Egress {
	for i, client := range []*http.Client{v4, v6} {
		if ctx.Err() != nil {
			break
		}
		if e := lookupEgress(ctx, client); e != nil {
			if ip, err := netip.ParseAddr(e.IP); err == nil && ip.Is4() == (i == 0) {
				return e
			}
		}
	}
	return nil
}

func (s *service) monitorEgress(ctx context.Context) {
	for ctx.Err() == nil {
		delay := 5 * time.Minute
		if e := preferredEgress(ctx, egressV4, egressV6); e != nil {
			s.egress.Store(e)
			delay = 30 * time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
