package center

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

type options struct {
	p.ExecutionOptions
	AccountLimit int               `json:"accountLimit"`
	LimitAction  string            `json:"limitAction"`
	Cleanup      int               `json:"cleanupSeconds"`
	Floor        int               `json:"creditFloor"`
	Idle         float64           `json:"idleWeight"`
	IdleCap      float64           `json:"idleMax"`
	ExpiryHours  int               `json:"expiryHours"`
	Explore      int               `json:"exploreSeconds"`
	BodyMB       int64             `json:"bodyMiB"` // 0: no Mesh-imposed inference body limit
	Aliases      map[string]string `json:"aliases"`
	Prices       map[string]price  `json:"prices"`
}

type price struct {
	Peak    rate `json:"peak"`
	OffPeak rate `json:"offPeak"`
}
type rate struct {
	Hit    float64 `json:"hit"`
	Miss   float64 `json:"miss"`
	Output float64 `json:"output"`
}

// Missing prices are not equivalent to an explicit zero price.
func (r *rate) UnmarshalJSON(data []byte) error {
	type wireRate rate
	var v wireRate
	if p.Decode(data, &v) != nil {
		return invalid("请填写完整的命中、未命中及输出价")
	}
	*r = rate(v)
	return nil
}
func (pr *price) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil || len(raw) != 2 || json.Unmarshal(raw["peak"], &pr.Peak) != nil || json.Unmarshal(raw["offPeak"], &pr.OffPeak) != nil {
		return invalid("请填写完整的高峰与空闲价")
	}
	return nil
}

// Protocol 1 Workers with fixed node slots also reject concurrency options
// above 32. Honor their advertised capacity and keep both wire values valid
// during upgrades, without changing the saved policy for other Workers.
func workerConcurrency(limit, nodeCapacity int) int {
	if nodeCapacity != p.UnboundedCapacity {
		return min(limit, 32)
	}
	return limit
}

func defaultOptions() *options {
	return &options{AccountLimit: 5, LimitAction: "warn",
		ExecutionOptions: p.ExecutionOptions{
			Concurrency: 3, SoftSeconds: 600, BackoffSeconds: 7200, Failures: 3,
			BreakSeconds: 1800, BreakMaxSeconds: 21600, FirstSeconds: 120,
			Fallback: true, Gzip: true, UserAgent: "WorkBuddyMesh/0.2", ClientName: "WorkBuddyMesh",
		},
		Cleanup: 300, Idle: 0.5, IdleCap: 5, ExpiryHours: 168, Explore: 1800,
		Aliases: map[string]string{}, Prices: map[string]price{},
	}
}

// Older domestic catalogs used cn: as a display prefix. Prefer explicit raw keys.
func (o options) rawModelNames() {
	for k, v := range o.Aliases {
		raw := strings.TrimPrefix(k, "cn:")
		if raw == k || o.Aliases[raw] == "" {
			o.Aliases[raw] = strings.TrimPrefix(v, "cn:")
		}
		if raw != k {
			delete(o.Aliases, k)
		}
	}
	for k, v := range o.Prices {
		if raw, ok := strings.CutPrefix(k, "cn:"); ok {
			if _, exists := o.Prices[raw]; !exists {
				o.Prices[raw] = v
			}
			delete(o.Prices, k)
		}
	}
}
func (o options) validate() error {
	if o.AccountLimit < 0 || o.AccountLimit > 1000 || (o.LimitAction != "warn" && o.LimitAction != "block") {
		return invalid("请检查设备账号上限和超限处理方式")
	}
	if !o.ExecutionOptions.Valid() {
		return invalid("请检查并发、超时、客户端标识与冷却范围，退避上限不得小于基础时间")
	}
	if o.BodyMB < 0 || o.BodyMB > math.MaxInt64>>20 {
		return invalid("请求体上限须为非负整数 MiB，0 表示不限")
	}
	if o.Cleanup < 60 || o.Cleanup > 86400 || o.Floor < 0 || o.Floor > 1000000 || o.Idle < 0 || o.Idle > 10 || o.IdleCap < 0 || o.IdleCap > 100 || o.ExpiryHours < 0 || o.ExpiryHours > 8760 || o.Explore < 0 || o.Explore > 604800 {
		return invalid("调度参数越界")
	}
	if o.Aliases == nil || o.Prices == nil {
		return invalid("模型映射和自定义价目必须是 JSON 对象")
	}
	valid := func(m string) bool {
		return p.ValidModel(m) && !strings.Contains(m, "*") && !strings.HasPrefix(strings.ToLower(m), "global:")
	}
	for k, v := range o.Aliases {
		if k != "*" && !valid(k) || !valid(v) || o.Aliases[v] != "" {
			return invalid("请填写国内版模型名，不支持链式映射、循环或局部通配符")
		}
	}
	for k, v := range o.Prices {
		if !valid(k) {
			return invalid("价目表中模型名无效")
		}
		for _, r := range []rate{v.Peak, v.OffPeak} {
			for _, n := range []float64{r.Hit, r.Miss, r.Output} {
				if n < 0 || n > 1000000 {
					return invalid("单价须在 0 至 1000000 之间")
				}
			}
		}
	}
	return nil
}
func (o options) resolve(name string, allowed []string) string {
	if target := o.Aliases[name]; target != "" {
		return target
	}
	if target := o.Aliases["*"]; target != "" && !slices.Contains(allowed, name) {
		return target
	}
	return name
}
func (o options) visible(models []string, rules requestPolicy) []string {
	out := []string{}
	for _, m := range models {
		if o.Aliases[m] == "" && !rules.denies(m) {
			out = append(out, m)
		}
	}
	for k, v := range o.Aliases {
		if k != "*" && !rules.denies(k) && !rules.denies(v) && slices.Contains(models, v) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Manager v2.12.3 price snapshot, CNY per million tokens, effective 2026-09-01.
// Store the rate at dispatch, not at receipt or display time.
var beijingTime = time.FixedZone("CST", 8*3600)

func peakAt(t time.Time) bool {
	t = t.In(beijingTime)
	h := t.Hour()
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday || !(h >= 9 && h < 12 || h >= 14 && h < 18) {
		return false
	}
	if t.Year() == 2026 {
		d := int(t.Month())*100 + t.Day()
		for _, span := range [][2]int{{101, 103}, {215, 223}, {404, 406}, {501, 505}, {619, 621}, {925, 927}, {1001, 1007}} {
			if d >= span[0] && d <= span[1] {
				return false
			}
		}
	}
	return true
}
func (o options) rateAt(model string, t time.Time) (rate, bool) {
	v, ok := o.Prices[model]
	if !ok {
		if t.Before(time.Date(2026, 9, 1, 0, 0, 0, 0, beijingTime)) {
			return rate{}, false
		}
		switch domesticID(model) {
		case "deepseek-flash", "deepseek-v4.1-flash", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp":
			v, ok = o.Prices["deepseek-flash"]
			if !ok {
				v = price{rate{0.04, 2, 8}, rate{0.02, 1, 4}}
			}
		case "deepseek-v4-pro":
			v, ok = o.Prices["deepseek-v4-pro"]
			if !ok {
				v = price{rate{0.3, 9, 27}, rate{0.15, 4.5, 13.5}}
			}
		default:
			return rate{}, false
		}
	}
	if peakAt(t) {
		return v.Peak, true
	}
	return v.OffPeak, true
}
func (r rate) estimate(u *p.Usage) *float64 {
	if u == nil || u.InputTokens == nil || u.OutputTokens == nil {
		return nil
	}
	var hit int64
	if u.CachedTokens != nil {
		hit = *u.CachedTokens
		if hit < 0 || hit > *u.InputTokens {
			return nil
		}
	}
	n := (float64(hit)*r.Hit + float64(*u.InputTokens-hit)*r.Miss + float64(*u.OutputTokens)*r.Output) / 1e6
	return &n
}
