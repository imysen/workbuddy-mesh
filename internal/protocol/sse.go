package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// FirstChatFrame buffers through the first data event so that comment
// heartbeats alone cannot disable the first-frame deadline.
func FirstChatFrame(src io.Reader) (io.Reader, error) {
	r := bufio.NewReader(src)
	for {
		frame, err := readEvent(r)
		if err != nil {
			return nil, err
		}
		frame = bytes.TrimPrefix(frame, []byte{0xef, 0xbb, 0xbf})
		if _, _, err := parseEvent(ChatCompletions, frame); err != nil {
			return nil, err
		}
		hasData := false
		for line := range bytes.SplitSeq(bytes.ReplaceAll(frame, []byte("\r"), []byte("\n")), []byte("\n")) {
			if v, ok := bytes.CutPrefix(line, []byte("data:")); ok && len(bytes.TrimSpace(v)) > 0 {
				hasData = true
				break
			}
		}
		if !hasData {
			continue
		}
		return io.MultiReader(bytes.NewReader(frame), r), nil
	}
}

// RelaySSE 逐事件转发原始字节。emit 应同步写出并刷新；一旦失败立刻停止，不能补发。
// 调用方负责给上游 HTTP 请求绑定 context，使阻塞中的读取也可以取消。
// 仅收到本协议的完整终止事件才返回 nil 错误，失败仍返回已观测到的用量。
func RelaySSE(operation string, src io.Reader, emit func([]byte) error) (*Usage, error) {
	if !member(operation, ChatCompletions, Responses) || src == nil || emit == nil {
		return nil, ErrInvalidRequest
	}
	r := bufio.NewReader(src)
	var usage *Usage
	first := true
	for {
		frame, err := readEvent(r)
		if err != nil {
			return usage, err
		}
		raw := frame
		if first {
			raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
			first = false
		}
		done, observed, err := parseEvent(operation, raw)
		usage = mergeUsage(usage, observed)
		if err == ErrEmptyReasoning && done {
			if emitErr := emit(frame); emitErr != nil {
				return usage, emitErr
			}
			return usage, err
		}
		if err != nil {
			return usage, err
		}
		if err = emit(frame); err != nil {
			return usage, err
		}
		if done {
			return usage, nil
		}
	}
}

// 以空行分帧而非按行转发，兼容 LF、CRLF 和 CR；最后缺空行时不能确认已结束。
func readEvent(r *bufio.Reader) ([]byte, error) {
	var frame []byte
	lineStart := 0
	for {
		c, err := r.ReadByte()
		if err != nil {
			if _, ok := err.(*ChatError); ok {
				return nil, err
			}
			return nil, ErrIncomplete
		}
		if len(frame) >= MaxEventBytes {
			return nil, ErrTooLarge
		}
		frame = append(frame, c)
		if c != '\n' && c != '\r' {
			continue
		}
		blank := len(frame)-1 == lineStart
		if c == '\r' {
			if next, _ := r.Peek(1); len(next) > 0 && next[0] == '\n' {
				if len(frame) >= MaxEventBytes {
					return nil, ErrTooLarge
				}
				_, _ = r.Discard(1)
				frame = append(frame, '\n')
			}
		}
		if blank {
			return frame, nil
		}
		lineStart = len(frame)
	}
}

func parseEvent(op string, frame []byte) (bool, *Usage, error) {
	if !utf8.Valid(frame) {
		return false, nil, ErrInvalidResponse
	}
	frame = bytes.ReplaceAll(frame, []byte("\r\n"), []byte("\n"))
	frame = bytes.ReplaceAll(frame, []byte("\r"), []byte("\n"))
	var event string
	var data []byte
	for line := range bytes.SplitSeq(frame, []byte("\n")) {
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			event = string(value)
		case "data":
			data = append(data, value...)
			data = append(data, '\n')
		}
	}
	eventError := member(event, "error", "response.failed", "response.incomplete", "response.cancelled")
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		if eventError {
			return false, nil, ErrUpstream
		}
		return false, nil, nil // 包括 SSE 注释和保活
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		if eventError {
			return false, nil, ErrUpstream
		}
		if op != ChatCompletions {
			return false, nil, ErrInvalidResponse
		}
		return true, nil, nil
	}
	var body object
	if !strictJSON(data, nil) || json.Unmarshal(data, &body) != nil || body == nil {
		if eventError {
			return false, nil, ErrUpstream
		}
		return false, nil, ErrInvalidResponse
	}
	kind := text(body["type"])
	usage, err := usageOf(op, body["usage"])
	if err != nil {
		return false, nil, err
	}
	if op == ChatCompletions {
		if eventError || failed(body) {
			return false, usage, DecodeChatError(data)
		}
		if body["choices"] == nil && (body["code"] != nil || body["data"] != nil) {
			if failure := DecodeChatError(data); failure.Code != 0 && failure.Code != 200 {
				return false, usage, failure
			}
		}
		if strings.HasPrefix(event, "response.") || strings.HasPrefix(kind, "response.") {
			return false, usage, ErrInvalidResponse
		}
		if _, ok := objects(body["choices"], true); !ok && (body["choices"] != nil || usage == nil) {
			return false, usage, ErrInvalidResponse
		}
		return false, usage, nil
	}
	var response object
	if embedded, ok := body["response"]; ok {
		if json.Unmarshal(embedded, &response) != nil || response == nil {
			return false, usage, ErrInvalidResponse
		}
		additional, err := usageOf(op, response["usage"])
		if err != nil {
			return false, usage, err
		}
		usage = mergeUsage(usage, additional)
	}
	if kind == "" {
		kind = event
	}
	if (event == "" || event == "message" || event == kind) && kind == "response."+text(response["status"]) && !hasResponseError(body) {
		if done, e := responseTerminal(response); done {
			return true, usage, e
		}
	}
	if eventError || failed(body) || failed(response) {
		return false, usage, ErrUpstream
	}
	if kind == "" {
		kind = event
	}
	if event != "" && event != "message" && event != kind || !strings.HasPrefix(kind, "response.") {
		return false, usage, ErrInvalidResponse
	}
	if kind != "response.completed" {
		return false, usage, nil
	}
	if status := text(response["status"]); status != "" && status != "completed" {
		return false, usage, ErrIncomplete
	}
	return true, usage, nil
}
