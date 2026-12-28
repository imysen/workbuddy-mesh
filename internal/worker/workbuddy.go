package worker

// Domestic WorkBuddy compatibility adapter; see THIRD_PARTY_NOTICES.md.
// No browser emulation, redirects, alternate identities or hidden retries.
import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	p "workbuddymesh/internal/protocol"
)

const loginOrigin = "https://copilot.tencent.com"
const workOrigin = "https://www.workbuddy.cn"

type workBuddy struct {
	client *http.Client
	// Published catalogs are immutable: a chat never waits for a directory refresh.
	efforts atomic.Pointer[map[string]p.EffortProfile]
}

func init() {
	official = &workBuddy{client: &http.Client{Transport: &http.Transport{TLSHandshakeTimeout: 7 * time.Second, ResponseHeaderTimeout: 90 * time.Second, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 32 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (w *workBuddy) request(ctx context.Context, method, endpoint string, c credential, data []byte) (*http.Response, failure) {
	return w.send(ctx, method, endpoint, c, data, p.ExecutionRequest{})
}

var chatTransports = map[bool]*http.Transport{false: chatTransport(false), true: chatTransport(true)}

func chatTransport(h2 bool) *http.Transport {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(h2)
	return &http.Transport{Protocols: protocols, TLSHandshakeTimeout: 7 * time.Second, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 32 << 10}
}
func (w *workBuddy) send(ctx context.Context, method, endpoint string, c credential, data []byte, in p.ExecutionRequest) (*http.Response, failure) {
	compressed := in.Options != nil && in.Options.Gzip && len(data) > 64<<10
	if compressed {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		if _, err := z.Write(data); err != nil || z.Close() != nil {
			return nil, failure{"invalidRequest", 400, 0}
		}
		data = buf.Bytes()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, failure{"invalidRequest", 400, 0}
	}
	req.GetBody = nil
	req.Header.Set("User-Agent", "WorkBuddyMesh/0.2")
	req.Header.Set("X-Domain", "www.workbuddy.cn")
	req.Header.Set("Content-Type", "application/json")
	if endpoint == workOrigin+"/v2/plugin/auth/token/refresh" {
		req.Header.Set("X-Refresh-Token", c.RefreshToken)
	} else if c.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	}
	if c.Subject != "" {
		req.Header.Set("X-User-Id", c.Subject)
	}
	if endpoint == workOrigin+"/console/account" {
		req.Header.Set("X-Client-Platform", "web")
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Origin", workOrigin)
		req.Header.Set("Referer", workOrigin+"/profile/account-settings")
	}
	if endpoint == workOrigin+"/v2/chat/completions" {
		req.Header.Set("Accept", "text/event-stream")
	}
	client := *w.client
	if o := in.Options; o != nil {
		if _, ok := client.Transport.(*http.Transport); ok {
			client.Transport = chatTransports[o.HTTP2]
		}
		if compressed {
			req.Header.Set("Content-Encoding", "gzip")
		}
		for k, v := range map[string]string{"User-Agent": o.UserAgent, "X-Product": o.ClientName, "X-IDE-Name": o.ClientName, "X-IDE-Type": o.ClientName, "X-IDE-Version": o.ClientVersion, "X-CLI-Version": o.CLIVersion} {
			if strings.TrimSpace(v) != "" {
				req.Header.Set(k, v)
			}
		}
		if o.ForwardIP && in.ClientIP != "" {
			req.Header.Set("X-Forwarded-For", in.ClientIP)
			req.Header.Set("X-Real-IP", in.ClientIP)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, failure{"networkError", 502, 0}
	}
	return res, failure{}
}

// Classify only structured metadata; never log the bearer challenge or upstream body.
func classifyResponse(res *http.Response, code int, msg string) failure {
	h := strings.ToLower(strings.Join(res.Header.Values("WWW-Authenticate"), ","))
	if (res.StatusCode == 401 || res.StatusCode == 403) && strings.Contains(h, "invalid_token") && strings.Contains(h, "revoked") {
		return failure{"credentialRevoked", 403, 0}
	}
	if (res.StatusCode == 401 || res.StatusCode == 403) && strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html") {
		return failure{"gatewayAuth", 502, 0}
	}
	msg = strings.ToLower(strings.TrimSpace(msg))
	if code == 11140 {
		if msg == "request illegal" {
			return failure{"accountRestricted", 403, 0}
		}
		if strings.Contains(msg, "rate limit") || strings.Contains(msg, "限流") || strings.Contains(msg, "too many requests") {
			return failure{"modelLimited", 429, 60}
		}
	}
	if code == 401 && res.StatusCode == 200 {
		return failure{"authorizationRequired", 403, 0}
	}
	return classifyWB(res.StatusCode, code)
}
func classifyWB(status, code int) failure {
	switch {
	case code == 12153:
		return failure{"sessionDead", 403, 0}
	case code == 11212 || code == 11216:
		return failure{"authorizationExpired", 403, 0}
	case code == 12005:
		return failure{"accountRestricted", 403, 0}
	case status == 429:
		return failure{"upstreamQueued", 429, 60}
	case status == 402:
		return failure{"quotaExhausted", 429, 0}
	case status == 403:
		return failure{"permissionDenied", 403, 0}
	case status == 401:
		return failure{"authorizationRequired", 403, 0}
	default:
		return failure{"upstreamError", 502, 0}
	}
}
func retryDelay(res *http.Response, f failure) failure {
	if f.code != "upstreamBusy" && f.code != "upstreamQueued" && f.code != "modelLimited" && f.code != "quotaExhausted" && f.code != "upstreamError" {
		return f
	}
	raw := res.Header.Get("Retry-After")
	if delay, err := strconv.ParseInt(raw, 10, 32); err == nil && delay > 0 {
		f.wait = int(delay)
	} else if date, err := http.ParseTime(raw); err == nil && time.Until(date) > 0 {
		f.wait = int(min(int64(2147483647), int64(time.Until(date)/time.Second)+1))
	}
	return f
}
func (w *workBuddy) read(ctx context.Context, method, endpoint string, c credential, data []byte, out any) failure {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res, f := w.request(ctx, method, endpoint, c, data)
	if f.code != "" {
		return f
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20+1))
	if err != nil || len(b) > 4<<20 {
		return failure{"invalidResponse", 502, 0}
	}
	var env struct {
		Code    *int
		Msg     string
		Message string
		Data    json.RawMessage
	}
	polling := method == http.MethodGet && (strings.HasPrefix(endpoint, loginOrigin+"/v2/plugin/auth/token?state=") || strings.HasPrefix(endpoint, loginOrigin+"/v2/plugin/login/account?state="))
	if polling && res.StatusCode == http.StatusGone {
		return failure{"authorizationExpired", 403, 0}
	}
	if json.Unmarshal(b, &env) != nil || env.Code == nil {
		return retryDelay(res, classifyResponse(res, -1, ""))
	}
	if env.Msg == "" {
		env.Msg = env.Message
	}
	if polling && (*env.Code != 0 || res.StatusCode != 200) {
		switch *env.Code {
		case 12005:
			return failure{"licenseSeatLimit", 403, 0}
		case 11212:
			return failure{"licenseExpired", 403, 0}
		case 11216:
			return failure{"trialExpired", 403, 0}
		}
		if scanExpired(env.Msg) {
			return failure{"authorizationExpired", 403, 0}
		}
		if (*env.Code == 11217 || *env.Code == 12151) && res.StatusCode == 200 {
			return failure{"waitingForScan", 202, 0}
		}
	}
	if *env.Code != 0 || res.StatusCode != 200 {
		return retryDelay(res, classifyResponse(res, *env.Code, env.Msg))
	}
	if json.Unmarshal(env.Data, out) != nil {
		return failure{"invalidResponse", 502, 0}
	}
	return failure{}
}

func scanExpired(message string) bool {
	text := strings.ToLower(message)
	if !strings.Contains(text, "过期") && !strings.Contains(text, "失效") && !strings.Contains(text, "expired") {
		return false
	}
	for _, subject := range []string{"二维码", "扫码链接", "登录链接", "授权链接", "state", "qr code", "qrcode"} {
		if strings.Contains(text, subject) {
			return true
		}
	}
	return false
}

func (w *workBuddy) Begin(ctx context.Context, _ p.AuthorizationRequest) (string, []byte, failure) {
	var auth struct{ State, AuthURL string }
	f := w.read(ctx, "POST", loginOrigin+"/v2/plugin/auth/state?platform=workbuddy", credential{}, []byte("{}"), &auth)
	if f.code != "" {
		return "", nil, f
	}
	if auth.State == "" || p.LoginState(auth.AuthURL) != auth.State {
		return "", nil, failure{"invalidAuthorizationLink", 502, 0}
	}
	return auth.AuthURL, []byte(auth.State), failure{}
}

type wbGrant struct {
	AccessToken, RefreshToken string
	ExpiresIn                 int64
}

func (g wbGrant) grant(uid string) (credential, failure) {
	if g.AccessToken == "" || !p.ValidID(uid) || g.ExpiresIn <= 0 || g.ExpiresIn > 366*86400 {
		return credential{}, failure{"invalidGrant", 502, 0}
	}
	expiry := time.Now().UTC().Add(time.Second * time.Duration(g.ExpiresIn))
	return credential{Subject: uid, AccessToken: g.AccessToken, RefreshToken: g.RefreshToken, ExpiresAt: &expiry}, failure{}
}
func (w *workBuddy) Poll(ctx context.Context, opaque []byte) (*credential, failure) {
	if len(opaque) == 0 {
		return nil, failure{"authorizationExpired", 403, 0}
	}
	suffix := "?state=" + url.QueryEscape(string(opaque))
	var g wbGrant
	f := w.read(ctx, "GET", loginOrigin+"/v2/plugin/auth/token"+suffix, credential{}, nil, &g)
	if f.code == "waitingForScan" {
		return nil, failure{}
	}
	if f.code != "" {
		return nil, f
	}
	if g.AccessToken == "" {
		return nil, failure{}
	}
	var user wbAccount
	f = w.read(ctx, "GET", loginOrigin+"/v2/plugin/login/account"+suffix, credential{AccessToken: g.AccessToken}, nil, &user)
	if f.code == "waitingForScan" {
		return nil, failure{}
	}
	if f.code != "" {
		return nil, f
	}
	c, f := g.grant(user.UID)
	if f.code != "" {
		return nil, f
	}
	c.Nickname = user.displayName()
	return &c, failure{}
}
func (w *workBuddy) Refresh(ctx context.Context, c credential) (credential, failure) {
	if c.RefreshToken == "" {
		return credential{}, failure{"authorizationExpired", 403, 0}
	}
	var g wbGrant
	f := w.read(ctx, "POST", workOrigin+"/v2/plugin/auth/token/refresh", c, nil, &g)
	if f.code != "" {
		if f.code == "authorizationRequired" {
			f = failure{"renewRejected", 403, 0}
		}
		if !terminalAuth(f.code) {
			f = failure{"refreshUnknown", 502, 0}
		}
		return credential{}, f
	}
	if g.RefreshToken == "" {
		return credential{}, failure{"refreshUnknown", 502, 0}
	}
	fresh, f := g.grant(c.Subject)
	if f.code == "" {
		fresh.Nickname = c.Nickname
	}
	return fresh, f
}

type creditBatch struct {
	CapacitySize, CapacityUsed, CycleCapacitySize, CycleCapacityUsed int64
	CapacityRemain, CycleCapacityRemain                              *int64
	DeductionEndTime                                                 int64
	ExpiredTime, PackageEndTime, CycleEndTime                        string
}

var cnZone = time.FixedZone("Asia/Shanghai", 8*3600)

const wallTime = "2006-01-02 15:04:05"

func (b creditBatch) batch(i int) p.Package {
	out := p.Package{PackageRef: "batch_" + strconv.Itoa(i+1)}
	size, used, left := b.CapacitySize, b.CapacityUsed, b.CapacityRemain
	if b.CycleCapacitySize > 0 {
		size, used, left = b.CycleCapacitySize, b.CycleCapacityUsed, b.CycleCapacityRemain
	}
	if left != nil && *left >= 0 {
		n := *left
		if b.CycleCapacitySize > 0 {
			n = min(n, size)
			if used > size-n && used <= size {
				n = size - used
			}
		}
		v := strconv.FormatInt(n, 10)
		out.RemainingCredits = &v
	}
	if b.DeductionEndTime > 0 && b.DeductionEndTime < 253402300800000 {
		v := time.UnixMilli(b.DeductionEndTime).UTC()
		out.ExpiresAt = &v
	} else {
		for _, text := range []string{b.ExpiredTime, b.PackageEndTime, b.CycleEndTime} {
			if t, err := time.ParseInLocation(wallTime, text, cnZone); err == nil {
				u := t.UTC()
				out.ExpiresAt = &u
				break
			}
		}
	}
	return out
}

type catalogPayload struct {
	Models []struct {
		ID               string
		Disabled, Hidden bool
		MaxOutputTokens  int64
		Tags             []string
		Reasoning        json.RawMessage
	}
	Agents []catalogAgent
}

type catalogAgent struct {
	Name   string
	Models []string
}

func (data catalogPayload) visible(enterprise bool, efforts map[string]p.EffortProfile) []string {
	allowed := map[string]bool{}
	for _, agent := range data.Agents {
		if !enterprise || agent.Name == "cli" {
			for _, id := range agent.Models {
				allowed[id] = true
			}
		}
	}
	ids := []string{}
	for _, m := range data.Models {
		id := strings.ToLower(m.ID)
		if !p.ValidModel(m.ID) || m.Disabled || m.Hidden || (enterprise || len(allowed) > 0) && !allowed[m.ID] ||
			strings.HasPrefix(id, "nes-") || strings.HasPrefix(id, "completion-") || strings.HasPrefix(id, "codewise-") ||
			m.MaxOutputTokens > 0 && m.MaxOutputTokens <= 256 || slices.ContainsFunc(m.Tags, func(tag string) bool {
			return tag == "text-to-image" || tag == "image-to-image" || tag == "text-to-video" || tag == "image-to-video"
		}) {
			continue
		}
		if raw := strings.TrimPrefix(m.ID, "cn:"); p.ValidModel(raw) {
			ids = append(ids, raw)
			// Optional metadata must not make an otherwise valid catalog unusable.
			var reasoning struct {
				SupportedEfforts      []string
				DefaultEffort, Effort string
			}
			if _, seen := efforts[raw]; seen || len(m.Reasoning) == 0 || json.Unmarshal(m.Reasoning, &reasoning) != nil {
				continue
			}
			def := reasoning.DefaultEffort
			if def == "" {
				def = reasoning.Effort
			}
			if len(reasoning.SupportedEfforts) > 0 || def != "" {
				efforts[raw] = p.EffortProfile{Supported: reasoning.SupportedEfforts, Default: def}
			}
		}
	}
	return ids
}

func stopCatalog(code string) bool {
	switch code {
	case "accountRestricted", "upstreamQueued", "permissionDenied", "quotaExhausted":
		return true
	}
	return false
}
func (w *workBuddy) Models(ctx context.Context, c credential) (p.CatalogResult, failure) {
	ctx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
	defer cancel()
	// Both endpoints are scoped to the same credential. Only CLI models from the personal endpoint qualify.
	var wg sync.WaitGroup
	var catalogs [2]catalogPayload
	var failures [2]failure
	for i, path := range []string{"/v3/config", "/console/enterprises/personal/models"} {
		wg.Go(func() {
			failures[i] = w.read(ctx, "GET", workOrigin+path, c, nil, &catalogs[i])
		})
	}
	wg.Wait()
	var out p.CatalogResult
	var ids [2][]string
	efforts := make(map[string]p.EffortProfile)
	for i, f := range failures {
		if terminalAuth(f.code) {
			return out, f
		}
		if f.code == "" {
			ids[i] = catalogs[i].visible(i == 1, efforts)
		}
	}
	// A populated personal catalog without the CLI scope is not evidence
	// that access to all CLI models was revoked. An explicit [] is different.
	missingScope := len(catalogs[1].Models) > 0 && !slices.ContainsFunc(catalogs[1].Agents, func(agent catalogAgent) bool { return agent.Name == "cli" && agent.Models != nil })
	out.Partial = missingScope || failures[0].code != "" || failures[1].code != "" || catalogs[0].Models == nil || catalogs[1].Models == nil
	out.Models = append(ids[0], ids[1]...)
	if len(out.Models) == 0 {
		for _, f := range failures {
			if stopCatalog(f.code) {
				return out, f
			}
		}
		for _, f := range failures {
			if f.code == "sessionDead" || f.code == "authorizationExpired" || f.code == "authorizationRequired" {
				return out, f
			}
		}
		for _, f := range failures {
			if f.code != "" {
				return out, f
			}
		}
		return out, failure{"emptyCatalog", 502, 0}
	}
	slices.Sort(out.Models)
	out.Models = slices.Compact(out.Models)
	if !out.Partial || w.efforts.Load() == nil {
		w.efforts.Store(&efforts)
	}
	return out, failure{}
}

func (w *workBuddy) Quota(ctx context.Context, c credential) ([]p.Package, *time.Time, failure) {
	now := time.Now().In(cnZone)
	packs := []p.Package{}
	for page := 1; page <= 20; page++ {
		body, _ := json.Marshal(map[string]any{"PageNumber": page, "PageSize": 100, "ProductCode": "p_tcaca", "Status": []int{0, 3}, "PackageEndTimeRangeBegin": now.Format(wallTime), "PackageEndTimeRangeEnd": now.AddDate(100, 0, 0).Format(wallTime)})
		var credit struct {
			Response struct {
				Data struct {
					Accounts   []creditBatch
					TotalCount *int
				}
			}
		}
		f := w.read(ctx, "POST", workOrigin+"/v2/billing/meter/get-user-resource", c, body, &credit)
		if f.code != "" {
			return nil, nil, f
		}
		items := credit.Response.Data.Accounts
		if items == nil || len(items) > 100 {
			return nil, nil, failure{"invalidQuota", 502, 0}
		}
		for _, item := range items {
			packs = append(packs, item.batch(len(packs)))
		}
		total := credit.Response.Data.TotalCount
		if len(items) < 100 || total != nil && *total <= len(packs) {
			observed := time.Now().UTC()
			return packs, &observed, failure{}
		}
		if total == nil {
			break
		}
	}
	return nil, nil, failure{"incompleteQuota", 502, 0}
}

type timedBody struct {
	io.Reader
	io.Closer
	cancel context.CancelCauseFunc
}

func (b *timedBody) Close() error { defer b.cancel(nil); return b.Closer.Close() }

var errFirstFrame = errors.New("首帧超时")

// Only count time blocked waiting for the next bytes from the provider.
// Time spent converting a frame or writing to the client isn't upstream idle.
type idleReader struct {
	io.Reader
	wait   time.Duration
	cancel context.CancelCauseFunc
}

func (r idleReader) Read(buf []byte) (int, error) {
	timer := time.AfterFunc(r.wait, func() { r.cancel(context.DeadlineExceeded) })
	n, err := r.Reader.Read(buf)
	if !timer.Stop() {
		return n, context.DeadlineExceeded
	}
	return n, err
}

func (w *workBuddy) Execute(ctx context.Context, c credential, in p.ExecutionRequest) (*http.Response, failure) {
	var catalog map[string]p.EffortProfile
	if snapshot := w.efforts.Load(); snapshot != nil {
		catalog = *snapshot
	}
	body, err := p.ChatPayloadWithEfforts(in.Operation, in.Payload, catalog)
	if err != nil {
		return nil, failure{"invalidRequest", 400, 0}
	}
	if c.Subject != "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(body, &obj); err != nil {
			return nil, failure{"invalidRequest", 400, 0}
		}
		get := func(key string) string { var v string; _ = json.Unmarshal(obj[key], &v); return strings.TrimSpace(v) }
		if get("prompt_cache_key") == "" {
			conv := get("conversation_id")
			if conv == "" {
				conv = get("conversationId")
			}
			obj["prompt_cache_key"], _ = json.Marshal(buildCacheKey(c.Subject, conv))
			body, err = json.Marshal(obj)
			if err != nil {
				return nil, failure{"invalidRequest", 400, 0}
			}
		}
	}
	wait := 120
	if in.Options != nil {
		wait = in.Options.FirstSeconds
	}
	call, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(time.Duration(wait)*time.Second, func() { cancel(errFirstFrame) })
	defer timer.Stop()
	timedOut := failure{"firstFrameTimeout", 504, 0}
	res, f := w.send(call, "POST", workOrigin+"/v2/chat/completions", c, body, in)
	if f.code != "" {
		cancel(nil)
		if context.Cause(call) == errFirstFrame {
			return nil, timedOut
		}
		return nil, f
	}
	wrapped := &timedBody{res.Body, res.Body, cancel}
	res.Body = wrapped
	// An upstream business error may use HTTP 200 and a JSON envelope. It
	// must not be mistaken for a broken SSE stream and retried as a transport error.
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || media == "application/json" || strings.HasSuffix(media, "+json") {
		defer res.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if context.Cause(call) == errFirstFrame {
			return nil, timedOut
		}
		return nil, chatRetry(res, p.DecodeChatError(data), in.Options)
	}
	if media != "text/event-stream" {
		res.Body.Close()
		return nil, failure{"incompleteResponse", 502, 0}
	}
	first, err := p.FirstChatFrame(wrapped.Reader)
	if !timer.Stop() {
		res.Body.Close()
		return nil, timedOut
	}
	if err != nil {
		res.Body.Close()
		var event *p.ChatError
		if errors.As(err, &event) {
			return nil, chatRetry(res, event, in.Options)
		}
		return nil, failure{"incompleteResponse", 502, 0}
	}
	wrapped.Reader = idleReader{first, 5 * time.Minute, cancel}
	result, err := p.ConvertChat(ctx, res, in)
	if err != nil {
		res.Body.Close()
		var event *p.ChatError
		if errors.As(err, &event) {
			return nil, chatRetry(res, event, in.Options)
		}
		return nil, failure{"incompleteResponse", 502, 0}
	}
	// Keep retry metadata for errors encountered after converting the first frame.
	if retry := res.Header.Get("Retry-After"); retry != "" {
		result.Header.Set("Retry-After", retry)
	}
	return result, failure{}
}
