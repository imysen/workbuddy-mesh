package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// 错误只给出类别，不能把 JSON 取值、原始上游错误或会话内容写入日志。
var (
	ErrInvalid        = errors.New("无效的内部协议数据")
	ErrInvalidRequest = errors.New("请求字段或模型参数不受支持")
	ErrIncomplete     = errors.New("未收到完整的推理终止信号")
	ErrUpstream       = errors.New("上游返回失败事件")
)

// Decode 对内部消息执行结构和语义校验。所有非 omitempty 字段必须出现，
// 即使值是 null。先校验到一个新值；失败不能污染已有的租约或快照。
func Decode(data []byte, dst any) error {
	v := reflect.ValueOf(dst)
	if !v.IsValid() || v.Kind() != reflect.Pointer || v.IsNil() {
		return ErrInvalid
	}
	typ := v.Elem().Type()
	if !strictJSON(data, typ) {
		return ErrInvalid
	}
	tmp := reflect.New(typ)
	if err := json.Unmarshal(data, tmp.Interface()); err != nil {
		return ErrInvalid
	}
	if msg, ok := tmp.Interface().(interface{ Validate() error }); ok {
		if err := msg.Validate(); err != nil {
			return err
		}
	}
	v.Elem().Set(tmp.Elem())
	return nil
}

// encoding/json 默认允许重复键、大小写别名、null 覆盖非指针值等。
// 逐层核对结构，确保同一个请求在中控和执行内核中不会有两种解释。
func strictJSON(data []byte, typ reflect.Type) bool {
	// Validate once using the same nesting rules as json.Unmarshal before
	// walking tokens for duplicate keys and internal envelope fields.
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if !checkValue(dec, typ) {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

type jsonField struct {
	typ      reflect.Type
	required bool
}

func fieldsOf(typ reflect.Type) map[string]jsonField {
	fields := make(map[string]jsonField, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		tag, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "-" {
			continue
		}
		if tag == "" {
			tag = f.Name
		}
		fields[tag] = jsonField{f.Type, !strings.Contains(opts, "omitempty")}
	}
	return fields
}

func checkValue(dec *json.Decoder, typ reflect.Type) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	if typ != nil {
		if tok == nil {
			return typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice
		}
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ == reflect.TypeFor[json.RawMessage]() || typ == reflect.TypeFor[time.Time]() {
			typ = nil
		}
	}
	switch tok {
	case json.Delim('{'):
		var fields map[string]jsonField
		if typ != nil && typ.Kind() == reflect.Struct {
			fields = fieldsOf(typ)
		}
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			field, known := fields[name]
			if fields != nil && !known {
				return false
			}
			if !checkValue(dec, field.typ) {
				return false
			}
		}
		for name, f := range fields {
			if f.required && !seen[name] {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		var child reflect.Type
		if typ != nil && typ.Kind() == reflect.Slice {
			child = typ.Elem()
		}
		for dec.More() {
			if !checkValue(dec, child) {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim(']')
	default:
		return true
	}
}
