package protocol

import (
	"encoding/json"
	"strconv"
	"strings"
)

// ChatError keeps only classification fields while converting a provider
// error. Its Error method and the wire receipt must never echo provider text.
type ChatError struct {
	Code     int
	Message  string
	messages []string
}

// Match a single complete field even if the envelope also has a display message.
func (e *ChatError) HasMessage(want string) bool {
	if e.Message == want {
		return true
	}
	for _, v := range e.messages {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}

func (*ChatError) Error() string { return ErrUpstream.Error() }
func (*ChatError) Unwrap() error { return ErrUpstream }

func DecodeChatError(raw []byte) *ChatError {
	type envelope struct {
		Code                                     json.RawMessage
		Message, Msg, DisplayMsg, DisplayMessage string
	}
	var body struct {
		envelope
		Error, Data json.RawMessage
	}
	e := new(ChatError)
	if json.Unmarshal(raw, &body) != nil {
		if !json.Valid(raw) {
			e.Message = strings.ToLower(strings.TrimSpace(string(raw)))
		}
		return e
	}
	var messages []string
	parse := func(v envelope) {
		n, _ := strconv.Atoi(strings.Trim(string(v.Code), `"`))
		if n > 0 && (e.Code == 0 || e.Code < 600 && n >= 600) {
			e.Code = n
		}
		for _, s := range []string{v.Msg, v.Message, v.DisplayMsg, v.DisplayMessage} {
			if s != "" {
				messages = append(messages, s)
			}
		}
	}
	parse(body.envelope)
	for _, nested := range []json.RawMessage{body.Error, body.Data} {
		var v envelope
		if len(nested) > 0 && json.Unmarshal(nested, &v) == nil {
			parse(v)
		}
	}
	if s := text(body.Error); s != "" {
		messages = append(messages, s)
	}
	e.messages = messages
	e.Message = strings.ToLower(strings.TrimSpace(strings.Join(messages, " ")))
	return e
}
