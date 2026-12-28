package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

type fields = map[string]any

// ChatPayload translates only the subset checked by ValidateRequest. The
// domestic provider streams Chat chunks even for a non-streaming caller.
func ChatPayload(op string, payload []byte) ([]byte, error) {
	return ChatPayloadWithEfforts(op, payload, nil)
}

// ChatPayloadWithEfforts uses the WorkBuddy directory already fetched by this worker.
func ChatPayloadWithEfforts(op string, payload []byte, catalog map[string]EffortProfile) ([]byte, error) {
	var bridge responseTools
	if _, err := validateRequest(op, payload, &bridge); err != nil {
		return nil, err
	}
	var req fields
	d := json.NewDecoder(bytes.NewReader(payload))
	d.UseNumber()
	if err := d.Decode(&req); err != nil {
		return nil, err
	}
	for k, v := range req {
		if !wireOption(op, k) || v == nil {
			delete(req, k)
		}
	}
	req["stream"] = true
	if req["prompt_cache_key"] == nil || req["prompt_cache_key"] == "" {
		delete(req, "prompt_cache_key")
	}
	if opts, ok := req["stream_options"].(fields); ok {
		if opts["include_usage"] == nil {
			opts["include_usage"] = true
		}
	} else {
		req["stream_options"] = fields{"include_usage": true}
	}
	normalizeTokenBudget(req)
	if reasoning, ok := req["reasoning"].(fields); ok {
		if effort, ok := reasoning["effort"].(string); ok && effort != "" {
			req["reasoning_effort"] = effort
		}
	}
	delete(req, "reasoning")
	if op == Responses {
		if prefs, ok := req["text"].(fields); ok {
			if format, ok := prefs["format"].(fields); ok {
				if format["type"] == "json_schema" {
					delete(format, "type")
					req["response_format"] = fields{"type": "json_schema", "json_schema": format}
				} else {
					req["response_format"] = format
				}
			}
		}
		delete(req, "text")
		var messages []any
		if item, ok := req["input"].(fields); ok {
			req["input"] = []any{item}
		}
		switch items := req["input"].(type) {
		case string:
			messages = []any{fields{"role": "user", "content": items}}
		case []any:
			for _, raw := range items {
				v := raw.(fields)
				switch v["type"] {
				case "reasoning", "item_reference", "additional_tools":
					continue
				case "function_call", "custom_tool_call", "tool_search_call":
					name, args := bridge.outbound(v), v["arguments"]
					if v["type"] == "custom_tool_call" {
						args = jsonString(fields{"input": v["input"]})
					}
					if v["type"] == "tool_search_call" {
						name = bridge.search
					}
					id, _ := v["call_id"].(string)
					if id == "" {
						id, _ = v["id"].(string)
					}
					call := fields{"type": "function", "id": id, "function": fields{"name": name, "arguments": args}}
					if n := len(messages); n > 0 && messages[n-1].(fields)["tool_calls"] != nil {
						last := messages[n-1].(fields)
						last["tool_calls"] = append(last["tool_calls"].([]any), call)
					} else {
						messages = append(messages, fields{"role": "assistant", "content": nil, "tool_calls": []any{call}})
					}
				case "function_call_output", "custom_tool_call_output", "tool_search_output":
					if v["type"] == "tool_search_output" {
						v["output"] = jsonString(fields{"tools": v["tools"], "status": "completed"})
					}
					messages = append(messages, fields{"role": "tool", "content": v["output"], "tool_call_id": v["call_id"]})
				default:
					role, _ := v["role"].(string)
					if role == "" {
						role = "user"
					}
					if v["content"] == nil {
						v["content"] = ""
					}
					messages = append(messages, fields{"role": role, "content": v["content"]})
				}
			}
		}
		delete(req, "tools")
		if len(bridge.tools) > 0 {
			req["tools"] = bridge.tools
		}
		req["messages"] = messages
		delete(req, "input")
	} else {
		// Chat clients may reuse Responses-style flat function declarations.
		tools, _ := req["tools"].([]any)
		for i, raw := range tools {
			tool := raw.(fields)
			if tool["function"] == nil {
				delete(tool, "type")
				tools[i] = fields{"type": "function", "function": tool}
			} else {
				tool["type"] = "function"
			}
		}
	}
	if err := bridge.applyChoice(req, op); err != nil {
		return nil, err
	}
	normalizeToolChoice(req)
	normalizeToolPatterns(req)
	normalizeImageURL(req)
	for _, raw := range req["messages"].([]any) {
		msg := raw.(fields)
		calls, _ := msg["tool_calls"].([]any)
		if len(calls) == 0 {
			delete(msg, "tool_calls")
		}
		for _, rawCall := range calls {
			call := rawCall.(fields)
			call["type"] = "function"
			fn := call["function"].(fields)
			switch a := fn["arguments"].(type) {
			case nil:
				fn["arguments"] = "{}"
			case fields:
				fn["arguments"] = jsonString(a)
			}
		}
		// Tool outputs have a separate multimodal normalizer in liftToolImages.
		if msg["role"] != "tool" {
			normalizeTextParts(msg)
		}
	}
	dropReasoningContentParts(req)
	msgs, _ := req["messages"].([]any)
	msgs, _ = reorderEarlyToolResults(msgs)
	msgs, _ = mergeAdjacentToolCalls(msgs)
	msgs, _ = repackToolResultBlocks(msgs)
	msgs, _ = cleanupOrphanToolCalls(msgs)
	if len(msgs) == 0 {
		return nil, ErrInvalidRequest
	}
	msgs = liftToolImages(msgs)
	guardEmptyTextParts(msgs)
	req["messages"] = msgs
	normalizeReasoning(req, catalog)
	return json.Marshal(req)
}

type functionCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type fragment struct {
	Index *int `json:"index"`
	functionCall
}
type callParts struct {
	id, name  string
	arguments strings.Builder
}
type chatDelta struct {
	Content   string     `json:"content,omitempty"`
	Role      string     `json:"role,omitempty"`
	Calls     []fragment `json:"tool_calls,omitempty"`
	Reasoning string     `json:"reasoning_content,omitempty"`
}
type chatChoice struct {
	Index   int        `json:"index"`
	Finish  string     `json:"finish_reason"`
	Delta   chatDelta  `json:"delta"`
	Message *chatDelta `json:"message,omitempty"`
}
type gathered struct {
	bridge               responseTools
	fallback             bool
	id, model, finish    string
	created              int64
	text, reasoning      strings.Builder
	parts                map[int]*callParts
	byID                 map[string]int
	nextIndex, lastIndex int
	calls                []functionCall
	seen, usedFallback   bool
}

// Match 2API's sparse index and missing-index handling. Only allocate for
// actual calls, never in proportion to a provider-supplied index.
func (g *gathered) mergeCall(f *fragment) error {
	if g.parts == nil {
		g.parts = make(map[int]*callParts)
		g.byID = make(map[string]int)
	}
	if f.Index == nil {
		idx, known := g.byID[f.ID]
		if f.ID == "" && len(g.parts) != 0 {
			idx = g.lastIndex
		} else if !known {
			for g.parts[g.nextIndex] != nil {
				g.nextIndex++
			}
			idx = g.nextIndex
		}
		f.Index = &idx
	}
	idx := *f.Index
	if idx < 0 {
		return ErrInvalidResponse
	}
	g.lastIndex = idx
	parts := g.parts[idx]
	if parts == nil {
		parts = &callParts{}
		g.parts[idx] = parts
	}
	if f.ID != "" {
		g.byID[f.ID] = idx
		parts.id = f.ID
	}
	if f.Function.Name != "" {
		if parts.name == f.Function.Name {
			f.Function.Name = "" // Streaming clients append each name fragment.
		} else {
			parts.name += f.Function.Name
		}
	}
	parts.arguments.WriteString(f.Function.Arguments)
	return nil
}

func (g *gathered) absorb(frame []byte) ([]chatChoice, error) {
	frame = bytes.TrimPrefix(frame, []byte{0xef, 0xbb, 0xbf})
	_, data := eventFields(frame)
	if len(data) == 0 || string(data) == "[DONE]" {
		return nil, nil
	}
	var body struct{ Choices []chatChoice }
	if json.Unmarshal(data, &body) != nil {
		return nil, ErrInvalidResponse
	}
	for i := range body.Choices {
		v := &body.Choices[i]
		// Some providers include a final full message after the deltas. Only
		// copy parts we haven't already received to avoid duplicate content.
		if v.Message != nil {
			if v.Delta.Content == "" && g.text.Len() == 0 {
				v.Delta.Content = v.Message.Content
			}
			if v.Delta.Reasoning == "" && g.reasoning.Len() == 0 {
				v.Delta.Reasoning = v.Message.Reasoning
			}
			if len(v.Delta.Calls) == 0 && len(g.parts) == 0 {
				v.Delta.Calls = v.Message.Calls
				for j := range v.Delta.Calls {
					if v.Delta.Calls[j].Index == nil {
						v.Delta.Calls[j].Index = &j
					}
				}
			}
			if v.Delta.Role == "" {
				v.Delta.Role = v.Message.Role
			}
			v.Message = nil
		}
		if v.Index != 0 {
			return nil, ErrInvalidResponse
		}
		g.seen = true
		if v.Finish != "" {
			g.finish = v.Finish
		}
		g.text.WriteString(v.Delta.Content)
		g.reasoning.WriteString(v.Delta.Reasoning)
		for j := range v.Delta.Calls {
			if err := g.mergeCall(&v.Delta.Calls[j]); err != nil {
				return nil, err
			}
		}
	}
	return body.Choices, nil
}
func (g *gathered) useFallback() bool {
	if !g.fallback || g.finish != "stop" || len(g.calls) > 0 || g.text.Len() != 0 || g.reasoning.Len() == 0 {
		return false
	}
	g.usedFallback = true
	g.text.WriteString(g.reasoning.String())
	return true
}
func (g *gathered) result(op string, u *Usage) fields {
	result := fields{"id": g.id, "model": g.model}
	if op == ChatCompletions {
		msg := fields{"role": "assistant", "content": g.text.String()}
		if len(g.calls) > 0 {
			msg["tool_calls"] = g.calls
			if g.text.Len() == 0 {
				msg["content"] = nil
			}
		}
		if g.reasoning.Len() > 0 {
			msg["reasoning_content"] = g.reasoning.String()
		}
		result["object"] = "chat.completion"
		result["created"] = g.created
		result["choices"] = []fields{{"index": 0, "finish_reason": g.finish, "message": msg}}
	} else {
		result["object"] = "response"
		result["created_at"] = g.created
		result["status"] = "completed"
		result["error"] = nil
		if reason := g.truncated(); reason != "" {
			result["status"] = "incomplete"
			result["incomplete_details"] = fields{"reason": reason}
		} else if g.reasoning.Len() > 0 && g.text.Len() == 0 && len(g.calls) == 0 {
			result["status"] = "failed"
			result["error"] = fields{"type": "upstream_error", "code": "empty_reasoning_only", "message": "Upstream returned no answer"}
		}
		output := []fields{}
		if g.text.Len() != 0 {
			output = append(output, fields{"id": "msg_" + g.id, "type": "message", "role": "assistant", "status": result["status"], "content": []fields{{"type": "output_text", "text": g.text.String(), "annotations": []any{}}}})
		}
		if g.reasoning.Len() > 0 && !g.usedFallback {
			output = append(output, fields{"id": "rs_" + g.id, "type": "reasoning", "summary": []fields{{"type": "summary_text", "text": g.reasoning.String()}}})
		}
		for i, c := range g.calls {
			fn := g.bridge.restore(c.Function.Name)
			item := fields{"id": fmt.Sprintf("fc_%s_%d", g.id, i), "type": "function_call", "status": result["status"], "call_id": c.ID, "name": fn.name, "arguments": c.Function.Arguments}
			if fn.namespace != "" {
				item["namespace"] = fn.namespace
			}
			if g.bridge.custom[g.bridge.forward[fn]] {
				var wrapper struct{ Input string }
				_ = json.Unmarshal([]byte(c.Function.Arguments), &wrapper)
				item["type"] = "custom_tool_call"
				item["input"] = wrapper.Input
				delete(item, "arguments")
			} else if g.bridge.search != "" && g.bridge.forward[fn] == g.bridge.search {
				delete(item, "name")
				delete(item, "namespace")
				item["type"] = "tool_search_call"
				item["execution"] = "client"
				item["arguments"] = json.RawMessage(c.Function.Arguments)
			}
			output = append(output, item)
		}
		result["output"] = output
	}
	if u != nil {
		usage := fields{}
		if op == ChatCompletions {
			if u.CachedTokens != nil {
				usage["prompt_tokens_details"] = fields{"cached_tokens": *u.CachedTokens}
			}
			usage["prompt_tokens"] = u.InputTokens
			usage["completion_tokens"] = u.OutputTokens
		} else {
			if u.CachedTokens != nil {
				usage["input_tokens_details"] = fields{"cached_tokens": *u.CachedTokens}
			}
			usage["input_tokens"] = u.InputTokens
			usage["output_tokens"] = u.OutputTokens
		}
		if u.InputTokens != nil && u.OutputTokens != nil {
			usage["total_tokens"] = *u.InputTokens + *u.OutputTokens
		}
		if u.Credits != nil {
			usage["credit"] = json.RawMessage(*u.Credits)
			usage["credits"] = *u.Credits
		}
		result["usage"] = usage
	}
	return result
}
func (g *gathered) truncated() string {
	switch g.finish {
	case "length", "max_tokens":
		return "max_output_tokens"
	case "content_filter":
		return "content_filter"
	}
	return ""
}
func (g *gathered) complete() error {
	for _, idx := range slices.Sorted(maps.Keys(g.parts)) {
		parts := g.parts[idx]
		c := functionCall{ID: parts.id, Type: "function"}
		c.Function.Name, c.Function.Arguments = parts.name, parts.arguments.String()
		g.calls = append(g.calls, c)
	}
	g.parts, g.byID = nil, nil
	if g.seen && g.truncated() != "" { // Never issue an executable call with partial arguments.
		g.calls = nil
		return nil
	}
	if !g.seen || g.finish == "" || (g.text.Len() == 0 && g.reasoning.Len() == 0 && len(g.calls) == 0) {
		return ErrIncomplete
	}
	for _, c := range g.calls {
		fn := g.bridge.restore(c.Function.Name)
		alias := g.bridge.forward[fn]
		if g.bridge.custom[alias] {
			var args object
			raw := []byte(c.Function.Arguments)
			if !strictJSON(raw, nil) || json.Unmarshal(raw, &args) != nil || len(args) != 1 || len(args["input"]) == 0 || args["input"][0] != '"' {
				return ErrIncomplete
			}
		} else if alias != "" && alias == g.bridge.search && !validSearchArguments([]byte(c.Function.Arguments)) {
			return ErrIncomplete
		}
		if c.ID == "" || c.Function.Name == "" || (strings.TrimSpace(c.Function.Arguments) != "" && !json.Valid([]byte(c.Function.Arguments))) {
			return ErrIncomplete
		}
	}
	return nil
}

type eventWriter struct {
	w       io.Writer
	counter int
	err     error
}

func (e *eventWriter) emit(kind string, v fields) {
	if e.err != nil {
		return
	}
	v["type"] = kind
	v["sequence_number"] = e.counter
	e.counter++
	b, err := json.Marshal(v)
	if err != nil {
		e.err = err
		return
	}
	_, e.err = fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", kind, b)
}
func (g *gathered) stream(ctx context.Context, in io.Reader, out io.Writer) error {
	e := eventWriter{w: out}
	started := false
	msgID := "msg_" + g.id
	begin := func() {
		if started {
			return
		}
		started = true
		e.emit("response.output_item.added", fields{"output_index": 0, "item": fields{"id": msgID, "type": "message", "role": "assistant", "status": "in_progress", "content": []any{}}})
		e.emit("response.content_part.added", fields{"item_id": msgID, "output_index": 0, "content_index": 0, "part": fields{"type": "output_text", "text": "", "annotations": []any{}}})
	}
	u, err := RelaySSE(ChatCompletions, in, func(frame []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		deltas, err := g.absorb(frame)
		if err != nil {
			return err
		}
		if e.counter == 0 && g.seen {
			e.emit("response.created", fields{"response": fields{"object": "response", "id": g.id, "model": g.model, "created_at": g.created, "status": "in_progress", "output": []any{}}})
		}
		for _, d := range deltas {
			if d.Delta.Content != "" {
				begin()
				e.emit("response.output_text.delta", fields{"item_id": msgID, "output_index": 0, "content_index": 0, "delta": d.Delta.Content})
			}
		}
		return e.err
	})
	if err != nil {
		return err
	}
	if err = g.complete(); err != nil {
		return err
	}
	if g.finish != "stop" && g.finish != "tool_calls" && g.truncated() == "" {
		return ErrIncomplete
	}
	if g.useFallback() {
		begin()
		e.emit("response.output_text.delta", fields{"item_id": msgID, "output_index": 0, "content_index": 0, "delta": g.text.String()})
	}
	response := g.result(Responses, u)
	for index, item := range response["output"].([]fields) {
		if item["type"] == "message" {
			begin()
			e.emit("response.output_text.done", fields{"item_id": msgID, "output_index": index, "content_index": 0, "text": g.text.String()})
			e.emit("response.content_part.done", fields{"item_id": msgID, "output_index": index, "content_index": 0, "part": item["content"].([]fields)[0]})
		} else if item["type"] == "reasoning" {
			ref := fields{"item_id": item["id"], "output_index": index, "summary_index": 0}
			e.emit("response.output_item.added", fields{"output_index": index, "item": fields{"type": "reasoning", "id": item["id"], "summary": []any{}}})
			ref["part"] = fields{"type": "summary_text", "text": ""}
			e.emit("response.reasoning_summary_part.added", ref)
			delete(ref, "part")
			ref["delta"] = g.reasoning.String()
			e.emit("response.reasoning_summary_text.delta", ref)
			delete(ref, "delta")
			ref["text"] = g.reasoning.String()
			e.emit("response.reasoning_summary_text.done", ref)
			delete(ref, "text")
			ref["part"] = item["summary"].([]fields)[0]
			e.emit("response.reasoning_summary_part.done", ref)
		} else if item["type"] == "tool_search_call" {
			e.emit("response.output_item.added", fields{"output_index": index, "item": item})
		} else if item["type"] == "custom_tool_call" {
			added := fields{"type": "custom_tool_call", "id": item["id"], "call_id": item["call_id"], "name": item["name"], "input": ""}
			if ns, ok := item["namespace"]; ok {
				added["namespace"] = ns
			}
			e.emit("response.output_item.added", fields{"output_index": index, "item": added})
			e.emit("response.custom_tool_call_input.delta", fields{"output_index": index, "item_id": item["id"], "delta": item["input"]})
			e.emit("response.custom_tool_call_input.done", fields{"output_index": index, "item_id": item["id"], "input": item["input"]})
		} else {
			added := fields{"id": item["id"], "type": "function_call", "call_id": item["call_id"], "name": item["name"], "arguments": "", "status": "in_progress"}
			if ns, ok := item["namespace"]; ok {
				added["namespace"] = ns
			}
			e.emit("response.output_item.added", fields{"output_index": index, "item": added})
			e.emit("response.function_call_arguments.delta", fields{"output_index": index, "item_id": item["id"], "delta": item["arguments"]})
			e.emit("response.function_call_arguments.done", fields{"output_index": index, "item_id": item["id"], "arguments": item["arguments"], "name": item["name"]})
		}
		e.emit("response.output_item.done", fields{"output_index": index, "item": item})
	}
	e.emit("response."+response["status"].(string), fields{"response": response})
	return e.err
}

// Translate only recognized Chat fields. Withhold the final marker until
// both the protocol terminator and the matching final choice are confirmed.
func (g *gathered) chatStream(ctx context.Context, in io.Reader, out io.Writer) error {
	emit := func(choices []fields, usage any) error {
		chunk := fields{"object": "chat.completion.chunk", "id": g.id, "created": g.created, "model": g.model, "choices": choices}
		if usage != nil {
			chunk["usage"] = usage
		}
		b, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "data: %s\n\n", b)
		return err
	}
	usage, err := RelaySSE(ChatCompletions, in, func(frame []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ds, err := g.absorb(frame)
		if err != nil {
			return err
		}
		for _, d := range ds {
			var finish any
			if d.Finish != "" && !g.fallback {
				finish = d.Finish
			}
			if err := emit([]fields{{"index": d.Index, "delta": d.Delta, "finish_reason": finish}}, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = g.complete(); err != nil {
		return err
	}
	if g.fallback {
		delta := chatDelta{}
		if g.useFallback() {
			delta.Content = g.text.String()
		}
		if err = emit([]fields{{"index": 0, "delta": delta, "finish_reason": g.finish}}, nil); err != nil {
			return err
		}
	}
	if usage != nil {
		if err = emit([]fields{}, g.result(ChatCompletions, usage)["usage"]); err != nil {
			return err
		}
	}
	_, err = io.WriteString(out, "data: [DONE]\n\n")
	return err
}

func ConvertChat(ctx context.Context, res *http.Response, in ExecutionRequest) (*http.Response, error) {
	var bridge responseTools
	meta, err := validateRequest(in.Operation, in.Payload, &bridge)
	if err != nil {
		return nil, err
	}
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if typ != "text/event-stream" {
		return nil, ErrInvalidResponse
	}
	g := gathered{fallback: in.Options != nil && in.Options.Fallback, id: "resp_" + in.ExecutionID, model: meta.Model, created: time.Now().Unix()}
	g.bridge = bridge
	reply := &http.Response{StatusCode: 200, Header: make(http.Header), ContentLength: -1}
	if meta.Stream {
		rd, wr := io.Pipe()
		reply.Body = rd
		reply.Header.Set("Content-Type", "text/event-stream")
		send := g.stream
		if in.Operation == ChatCompletions {
			g.id = "chatcmpl_" + in.ExecutionID
			send = g.chatStream
		}
		go func() { defer res.Body.Close(); _ = wr.CloseWithError(send(ctx, res.Body, wr)) }()
		return reply, nil
	}
	defer res.Body.Close()
	u, err := RelaySSE(ChatCompletions, res.Body, func(frame []byte) error { _, err := g.absorb(frame); return err })
	if err != nil {
		return nil, err
	}
	if err = g.complete(); err != nil {
		return nil, err
	}
	if in.Operation == Responses && g.finish != "stop" && g.finish != "tool_calls" && g.truncated() == "" {
		return nil, ErrIncomplete
	}
	if in.Operation == ChatCompletions {
		g.id = "chatcmpl_" + in.ExecutionID
	}
	g.useFallback()
	b, err := json.Marshal(g.result(in.Operation, u))
	if err != nil {
		return nil, err
	}
	reply.Header.Set("Content-Type", "application/json")
	reply.Body = io.NopCloser(bytes.NewReader(b))
	return reply, nil
}
