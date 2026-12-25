package protocol

import (
	"net/netip"
	"strings"
	"time"
	"unicode"
)

// Machine is optional heartbeat metadata, independent of account snapshots.
type Machine struct {
	OS        string  `json:"os"`
	Kernel    string  `json:"kernel,omitempty"`
	CPUs      int     `json:"cpus"`
	MemoryMiB int64   `json:"memoryMiB,omitempty"`
	Mode      string  `json:"mode"`
	Egress    *Egress `json:"egress,omitempty"`
}

// Egress describes the route to the IP lookup service, not a node identity.
type Egress struct {
	IP        string    `json:"ip"`
	Location  string    `json:"location,omitempty"`
	ISP       string    `json:"isp,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

func (e *Egress) Valid() bool {
	ip, err := netip.ParseAddr(e.IP)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedAddressSpace.Contains(ip) || e.CheckedAt.IsZero() || e.CheckedAt.After(time.Now().Add(5*time.Minute)) {
		return false
	}
	return len(e.Location) <= 128 && len(e.ISP) <= 96 && strings.IndexFunc(e.Location+e.ISP, unicode.IsControl) < 0
}
