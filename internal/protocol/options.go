package protocol

import (
	"math"
	"regexp"
)

const (
	MaxAccountConcurrency = 64
	// Protocol 1 Center versions interpret a zero snapshot capacity as busy.
	// Use the largest portable counter instead, also valid on ARMv7 Workers.
	UnboundedCapacity = math.MaxInt32
)

// ExecutionOptions is sent only over the authenticated execution channel.
// Keeping it out of the JSON envelope allows rolling upgrades of protocol v1.
type ExecutionOptions struct {
	Concurrency     int    `json:"concurrency"`
	SoftSeconds     int    `json:"softSeconds"`
	BackoffSeconds  int    `json:"backoffSeconds"`
	EmptySeconds    int    `json:"emptySeconds"`
	Failures        int    `json:"failures"`
	BreakSeconds    int    `json:"breakSeconds"`
	BreakMaxSeconds int    `json:"breakMaxSeconds"`
	FirstSeconds    int    `json:"firstSeconds"`
	Fallback        bool   `json:"reasoningFallback"`
	Gzip            bool   `json:"gzip"`
	HTTP2           bool   `json:"http2"`
	UserAgent       string `json:"userAgent"`
	ClientName      string `json:"clientName"`
	ClientVersion   string `json:"clientVersion"`
	CLIVersion      string `json:"cliVersion"`
	ForwardIP       bool   `json:"forwardIp"`
}

var printable = regexp.MustCompile(`^[ -~]{0,128}$`)

func (o ExecutionOptions) Valid() bool {
	return o.Concurrency >= 0 && o.Concurrency <= MaxAccountConcurrency && o.SoftSeconds >= 1 && o.BackoffSeconds >= o.SoftSeconds && o.BackoffSeconds <= 604800 && o.EmptySeconds >= 0 && o.EmptySeconds <= 604800 && o.Failures >= 1 && o.Failures <= 100 && o.BreakSeconds >= 1 && o.BreakMaxSeconds >= o.BreakSeconds && o.BreakMaxSeconds <= 604800 && o.FirstSeconds >= 30 && o.FirstSeconds <= 600 && printable.MatchString(o.UserAgent) && printable.MatchString(o.ClientName) && printable.MatchString(o.ClientVersion) && printable.MatchString(o.CLIVersion)
}
