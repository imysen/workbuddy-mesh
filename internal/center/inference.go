package center

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

func inferError(w http.ResponseWriter, status int, code, msg string) {
	kind := "invalid_request_error"
	if status == 401 {
		kind = "authentication_error"
	} else if status == 429 {
		kind = "rate_limit_error"
	} else if status >= 500 {
		kind = "server_error"
	}
	respond(w, status, map[string]any{"error": map[string]string{"type": kind, "code": code, "message": msg}})
}
func (s *server) infer(w http.ResponseWriter, r *http.Request) {
	requestID := "req_" + token()[:22]
	w.Header().Set("X-Request-ID", requestID)
	w.Header().Set("Cache-Control", "no-store")
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(secret, "mesh-") || len(secret) != 48 {
		inferError(w, 401, "invalid_key", "请提供有效的客户端 API 密钥")
		return
	}
	key, err := parseKey(s.db.QueryRow(activeKeySQL, hashText(secret)))
	if err != nil {
		inferError(w, 401, "invalid_key", "密钥无效或已撤销")
		return
	}
	rules, err := readRequestPolicy(s.db)
	if err != nil {
		inferError(w, 503, "storage", "无法读取请求配置")
		return
	}
	pol, err := readPolicy(s.db)
	if err != nil {
		inferError(w, 503, "storage", "无法读取策略")
		return
	}
	if r.URL.Path == "/v1/models" {
		list, err := s.inventory(s.db, pol, time.Now(), "")
		if err != nil {
			inferError(w, 503, "storage", "无法读取模型目录")
			return
		}
		data := []map[string]any{}
		for _, m := range pol.Advanced.visible(modelList(list, key.Models), rules) {
			data = append(data, map[string]any{"id": m, "object": "model", "created": 0, "owned_by": "workbuddy"})
		}
		respond(w, 200, map[string]any{"object": "list", "data": data})
		return
	}
	for _, field := range []string{"Idempotency-Key", "X-Session-ID", "X-Conversation-ID"} {
		if vals := r.Header.Values(field); len(vals) > 1 || len(vals) == 1 && strings.TrimSpace(vals[0]) == "" {
			inferError(w, 400, "invalid_header", "会话或幂等标识无效")
			return
		}
	}
	// Match the upstream JSON handlers: the body determines the format.
	// The API and console may share a server with shorter admin deadlines.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(5 * time.Minute))
	_ = controller.SetWriteDeadline(time.Time{})
	var body io.Reader = r.Body
	limit := pol.Advanced.BodyMB << 20
	if limit > 0 {
		body = http.MaxBytesReader(w, r.Body, limit)
	}
	raw, err := io.ReadAll(body)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		inferError(w, 413, "request_too_large", "请求正文超过 Mesh 中控设置的 "+strconv.FormatInt(pol.Advanced.BodyMB, 10)+" MiB 上限")
		return
	}
	if err != nil {
		inferError(w, 400, "invalid_body", "无法读取请求正文")
		return
	}
	op := p.ChatCompletions
	if r.URL.Path == "/v1/responses" {
		op = p.Responses
	}
	req, raw, err := parseClientRequest(op, raw)
	if err != nil {
		inferError(w, 400, "invalid_request", "模型请求无效或包含不支持的字段")
		return
	}
	original := req.Model
	req.Model = pol.Advanced.resolve(strings.TrimPrefix(original, "cn:"), key.Models)
	if !slices.Contains(key.Models, req.Model) {
		inferError(w, 403, "model_denied", "密钥未获授权使用此模型")
		return
	}
	if rules.denies(original) || rules.denies(req.Model) {
		inferError(w, 403, "model_blocked", "此模型已被中控禁用")
		return
	}
	conversation := r.Header.Get("X-Conversation-ID")
	if conversation == "" {
		conversation = r.Header.Get("X-Session-ID")
	}
	if req.Model != original || conversation != "" {
		var body promptFields
		if p.Decode(raw, &body) != nil {
			inferError(w, 400, "invalid_request", "请求无效")
			return
		}
		body["model"] = []byte(jsonText(req.Model))
		if conversation != "" && promptText(body["conversation_id"]) == "" && promptText(body["conversationId"]) == "" {
			body["conversation_id"] = []byte(jsonText(hashText(key.ID + "\x00" + conversation)))
		}
		raw = []byte(jsonText(body))
	}
	raw, err = rules.apply(op, raw)
	if limit > 0 && int64(len(raw)) > limit {
		inferError(w, 413, "request_too_large", "应用提示词后请求正文超过 Mesh 中控设置的 "+strconv.FormatInt(pol.Advanced.BodyMB, 10)+" MiB 上限")
		return
	}
	if err != nil {
		inferError(w, 400, "invalid_context", "应用请求配置失败，请检查历史轮数和工具调用配对")
		return
	}
	in := p.ExecutionRequest{RequestID: requestID, ExecutionID: "exec_" + token()[:22], Operation: op, Payload: raw}
	reserve := func() (node, error) { return s.reserveVersion(r, key.ID, req.Model, &in, pol.Version, rules.Version) }
	n, err := reserve()
	var unavailable *problem
	if errors.As(err, &unavailable) && unavailable.code == "unavailable" && s.checkBalance(r.Context(), req.Model, len(in.Payload)) {
		// No dispatch has taken place. Recheck the API key, ownership, lease and quota in a new transaction.
		n, err = reserve()
	}
	if err != nil {
		var e *problem
		if errors.As(err, &e) {
			w.Header().Set("X-Request-ID", in.RequestID)
			inferError(w, e.status, e.code, e.message)
		} else {
			inferError(w, 503, "storage", "无法登记请求")
		}
		return
	}
	s.dispatch(w, r, n, in, req.Stream)
}

// Only legacy Workers enforce a 4 MiB ceiling on the execution payload.
// Filter before ranking, including sticky sessions, during rolling upgrades.
const legacyWorkerBytes = 4 << 20

func (s *server) checkBalance(ctx context.Context, model string, size int) bool {
	pol, err := readPolicy(s.db)
	if err != nil {
		return false
	}
	rows, err := s.inventory(s.db, pol, time.Now(), "")
	if err != nil {
		return false
	}
	for _, a := range rows {
		if size > legacyWorkerBytes && !a.largeRequests {
			continue
		}
		if a.Availability != "unknown_quota" || a.Account.State != "ready" || a.busy > 0 || a.nodeFull() || !slices.Contains(a.models, model) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		res, err := s.call(ctx, node{ID: a.NodeID, IP: a.ip, Pin: a.pin}, "accounts/balance", p.CatalogRequest{AccountRef: a.Account.AccountRef, OwnerEpoch: a.Account.OwnerEpoch, Epoch: a.epoch})
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == 204
	}
	return false
}
func (s *server) reserve(r *http.Request, keyID, model string, in *p.ExecutionRequest) (node, error) {
	return s.reserveVersion(r, keyID, model, in, 0, 0)
}
func (s *server) reserveVersion(r *http.Request, keyID, model string, in *p.ExecutionRequest, version, rulesVersion int64) (node, error) {
	var n node
	err := s.write(r, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		var allowed bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM api_keys WHERE id=? AND revoked=0)`, keyID).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return &problem{401, "invalid_key", "密钥已撤销"}
		}
		if id := r.Header.Get("Idempotency-Key"); id != "" {
			h := hashText(keyID + "\x00" + id)
			res, err := tx.Exec(`INSERT INTO idempotency VALUES(?,?,?) ON CONFLICT(hash) DO UPDATE SET request=excluded.request,expires=excluded.expires WHERE idempotency.expires<=?`, h, in.RequestID, now.Add(24*time.Hour).UnixMilli(), now.UnixMilli())
			if err != nil {
				return err
			}
			if count, _ := res.RowsAffected(); count == 0 {
				if err = tx.QueryRow(`SELECT request FROM idempotency WHERE hash=?`, h).Scan(&in.RequestID); err != nil {
					return err
				}
				return &problem{409, "duplicate_request", "相同幂等键已使用，请按原请求 ID 查询"}
			}
		}
		pol, err := readPolicy(tx)
		if err != nil {
			return err
		}
		if version != 0 {
			rules, err := readRequestPolicy(tx)
			if err != nil {
				return err
			}
			if pol.Version != version || rules.Version != rulesVersion {
				return conflict("请求配置已变化，请重新提交")
			}
		}
		var sticky, session string
		if user := r.Header.Get("X-Session-ID"); user != "" && pol.Sticky > 0 {
			session = hashText(keyID + "\x00" + model + "\x00" + user)
			if err = tx.QueryRow(`SELECT account FROM affinity WHERE hash=? AND expires>?`, session, now.UnixMilli()).Scan(&sticky); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		list, err := s.inventory(tx, pol, now, "")
		if err != nil {
			return err
		}
		if len(in.Payload) > legacyWorkerBytes {
			var legacy, capable bool
			list = slices.DeleteFunc(list, func(a accountView) bool {
				if slices.Contains(a.models, model) {
					switch a.Availability {
					case "ready", "busy", "unknown_quota", "queued":
						legacy = legacy || !a.largeRequests
						capable = capable || a.largeRequests
					}
				}
				return !a.largeRequests
			})
			if legacy && !capable {
				return &problem{503, "worker_upgrade_required", "该模型在线的 Worker 仅支持 4 MiB 请求，请升级 Worker 后重试"}
			}
		}
		if err = rankCandidates(tx, list, model, pol.Advanced, now); err != nil {
			return err
		}
		a, busy := choose(list, model, sticky, pol.Strategy)
		if a == nil {
			if busy {
				return &problem{429, "capacity", "执行名额已满"}
			}
			return &problem{503, "unavailable", "暂无可用账号，请检查节点、授权和余额"}
		}
		n = node{ID: a.NodeID, IP: a.ip, Pin: a.pin}
		in.NodeID = n.ID
		in.Epoch = a.epoch
		in.AccountRef = a.Account.AccountRef
		in.OwnerEpoch = a.Account.OwnerEpoch
		opts := pol.Advanced.ExecutionOptions
		opts.Concurrency = workerConcurrency(opts.Concurrency, a.capacity)
		in.Options = &opts
		if in.Options.ForwardIP {
			if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && net.ParseIP(host) != nil {
				in.ClientIP = host
			}
		}
		in.Deadline = now.Add(max(5*time.Minute, time.Duration(in.Options.FirstSeconds+120)*time.Second))
		if rate, ok := pol.Advanced.rateAt(model, now); ok {
			if _, err = tx.Exec(`INSERT INTO execution_prices VALUES(?,?,?,?)`, in.ExecutionID, rate.Hit, rate.Miss, rate.Output); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl) VALUES(?,?,?,?,?,?,?,?,?,?,'dispatched',?,?)`, in.ExecutionID, in.RequestID, keyID, n.ID, in.Epoch, in.AccountRef, in.OwnerEpoch, model, now.UnixMilli(), in.Deadline.UnixMilli(), session, pol.Sticky)
		return err
	})
	return n, err
}
func writeExecutionError(w http.ResponseWriter, res *http.Response) {
	code, status := "execution_failed", 502
	var reason p.WorkerError
	if data, err := io.ReadAll(io.LimitReader(res.Body, 8192)); err == nil && p.Decode(data, &reason) == nil {
		code = reason.ErrorCode
		if reason.RetryAfterSeconds > 0 && res.StatusCode != http.StatusRequestEntityTooLarge {
			w.Header().Set("Retry-After", strconv.Itoa(reason.RetryAfterSeconds))
		}
	}
	switch res.StatusCode {
	case 400, 409, 413, 429, 503, 504:
		status = res.StatusCode
	}
	messages := map[string]string{
		"credentialBusy":          "账号正在更新授权，请稍后重试",
		"capacity":                "Worker 当前没有可用的执行名额",
		"upstreamRequestTooLarge": "WorkBuddy 上游拒绝了过大的请求体（HTTP 413）",
		"requestTooLarge":         "请求体超过 Worker 的接收上限（HTTP 413）",
		"promptTooLong":           "上下文过长，请缩短历史记录", "invalidImage": "上游无法处理图片，请检查格式及模型是否支持图片",
		"toolMismatch": "工具调用与结果不匹配", "emptyContent": "消息内容为空", "badParams": "上游不接受请求参数或工具定义",
		"upstreamBusy": "上游服务繁忙，请稍后重试", "modelBusy": "模型繁忙，请稍后重试", "modelMissing": "上游没有此模型，请核对模型 ID 及大小写", "modelUnavailable": "当前账号类型无权使用此模型", "emptyReasoningOnly": "上游只返回思考内容，没有正文或工具调用",
	}
	message := messages[code]
	if message == "" {
		message = "执行失败，请按请求 ID 查看记录"
	}
	inferError(w, status, code, message)
}

func (s *server) dispatch(w http.ResponseWriter, r *http.Request, n node, in p.ExecutionRequest, stream bool) {
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	go s.watchExecution(ctx, cancel, n, in.ExecutionID, in.Deadline)
	controller := http.NewResponseController(w)
	complete := false
	defer func() {
		if !complete {
			_, _ = s.db.Exec(`UPDATE executions SET state='unknown' WHERE id=? AND receipt IS NULL`, in.ExecutionID)
		}
	}()
	res, err := s.call(ctx, n, "executions", in)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			inferError(w, 504, "deadline_exceeded", "已超时，请按原请求 ID 核对")
		} else {
			inferError(w, 502, "worker_unreachable", "节点连接中断，请按原请求 ID 核对")
		}
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		writeExecutionError(w, res)
		return
	}
	_, _ = s.db.Exec(`UPDATE executions SET state='running' WHERE id=? AND receipt IS NULL`, in.ExecutionID)
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if stream && typ == "text/event-stream" {
		started := false
		_, err = p.RelaySSE(in.Operation, res.Body, func(frame []byte) error {
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Accel-Buffering", "no")
				started = true
			}
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Minute))
			if _, err := w.Write(frame); err != nil {
				return err
			}
			err := controller.Flush()
			_ = controller.SetWriteDeadline(time.Time{})
			return err
		})
		if errors.Is(err, p.ErrEmptyReasoning) {
			complete = true
			return
		}
		if err != nil {
			if !started {
				inferError(w, 502, "incomplete_stream", "未收到有效的响应事件")
			} else if r.Context().Err() == nil {
				panic(http.ErrAbortHandler)
			}
			return
		}
		complete = true
		return
	}
	if !stream && typ == "application/json" {
		data, err := io.ReadAll(res.Body)
		if err == nil {
			_, err = p.ParseResponse(in.Operation, data)
		}
		if err == nil {
			w.Header().Set("Content-Type", "application/json")
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Minute))
			_, err = w.Write(data)
			complete = err == nil
			return
		}
	}
	inferError(w, 502, "invalid_response", "节点响应不完整或类型不匹配")
}
