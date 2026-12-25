package center

import (
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

// The running Center owns this policy. A release selected for installation
// must never weaken it. CNB reads these declarations when building the manifest.
const minimumWorkerVersion = "v0.2.2"

var supportedProtocols = []int{1}

func workerIssue(version string, protocol int) string {
	if !slices.Contains(supportedProtocols, protocol) {
		return "protocol_incompatible"
	}
	if Version == "dev" && (version == "dev" || version == "") {
		return ""
	}
	if !semver.IsValid(version) {
		return "version_invalid"
	}
	if semver.Compare(version, minimumWorkerVersion) < 0 {
		return "version_low"
	}
	return ""
}

var releaseID = regexp.MustCompile(`^(?:v[0-9][a-zA-Z0-9.+_-]{0,60}|c[0-9][a-zA-Z0-9.\-]{0,60}-w[0-9][a-zA-Z0-9.\-]{0,60})$`)

func (m ReleaseManifest) key() string {
	if m.SchemaVersion == 2 {
		return m.Release
	}
	return m.Version
}
func (m ReleaseManifest) protocol() int {
	if m.SchemaVersion == 2 {
		return m.WorkerProtocol
	}
	return 1
}
func (m ReleaseManifest) compatible() error {
	switch workerIssue(m.Version, m.protocol()) {
	case "protocol_incompatible":
		return conflict("当前中控不支持目标 Worker 的通信协议，请先检查中控版本")
	case "version_low":
		return conflict("目标 Worker 低于中控最低支持版本 " + minimumWorkerVersion)
	case "version_invalid":
		return conflict("Worker 版本无效")
	}
	return nil
}
func pairID(center, worker string) string {
	return "c" + strings.TrimPrefix(center, "v") + "-w" + strings.TrimPrefix(worker, "v")
}
func (m ReleaseManifest) validPair() bool {
	if m.SchemaVersion == 0 || m.SchemaVersion == 1 {
		return m.Release == "" && m.WorkerProtocol == 0 && m.CenterVersion == "" && m.WorkerRelease == "" && m.MinimumWorkerVersion == "" && len(m.SupportedProtocols) == 0 && m.WorkerVersion == ""
	}
	if m.SchemaVersion != 2 || m.Version != m.WorkerVersion || !semver.IsValid(m.Version) ||
		!semver.IsValid(m.CenterVersion) || !semver.IsValid(m.MinimumWorkerVersion) ||
		semver.Compare(m.Version, m.MinimumWorkerVersion) < 0 || m.WorkerProtocol < 1 ||
		!slices.Contains(m.SupportedProtocols, m.WorkerProtocol) {
		return false
	}
	origin, _, ok := strings.Cut(m.WorkerRelease, "-w")
	if !ok || !strings.HasPrefix(origin, "c") {
		return false
	}
	sourceCenter := "v" + origin[1:]
	return releaseID.MatchString(m.Release) && m.Release == pairID(m.CenterVersion, m.Version) &&
		semver.IsValid(sourceCenter) && semver.Compare(sourceCenter, m.CenterVersion) <= 0 &&
		releaseID.MatchString(m.WorkerRelease) && m.WorkerRelease == pairID(sourceCenter, m.Version)
}

func (n *node) compareWorker(m *ReleaseManifest) {
	if m == nil || m.compatible() != nil {
		return
	}
	n.TargetRelease = m.key()
	n.TargetVersion = m.Version
	n.UpdateState = versionState(n.Version, m.Version)
	if n.VersionIssue != "" || (n.UpdateState == "current" && n.Protocol != m.protocol()) {
		n.UpdateState = "incompatible"
	}
}

func versionState(current, latest string) string {
	if !semver.IsValid(current) || !semver.IsValid(latest) {
		return "unknown"
	}
	switch semver.Compare(current, latest) {
	case 1:
		return "ahead"
	case -1:
		return "available"
	default:
		return "current"
	}
}
