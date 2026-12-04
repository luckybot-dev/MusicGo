package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// APIError 是服务端统一错误体 { "error": { "code", "message", "details" } } 的强类型表示。
type APIError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *APIError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// DetailString 读取 details 中的字符串字段。
func (e *APIError) DetailString(key string) string {
	if e == nil || e.Details == nil {
		return ""
	}
	switch v := e.Details[key].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

// DetailInt 读取 details 中的整数字段。
func (e *APIError) DetailInt(key string) (int, bool) {
	if e == nil || e.Details == nil {
		return 0, false
	}
	switch v := e.Details[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

// ExistingEntryID 从 duplicate_track 的 details.existing_entry 中取出已存在条目的 ID。
func (e *APIError) ExistingEntryID() string {
	if e == nil || e.Details == nil {
		return ""
	}
	raw, ok := e.Details["existing_entry"]
	if !ok {
		return ""
	}
	switch v := raw.(type) {
	case map[string]any:
		if id, ok := v["id"].(string); ok {
			return id
		}
		if id, ok := v["entry_id"].(string); ok {
			return id
		}
	case string:
		return v
	}
	return ""
}

// AsAPIError 是 errors.As 的便捷包装。
func AsAPIError(err error) (*APIError, bool) {
	var ae *APIError
	if err == nil {
		return nil, false
	}
	if errors.As(err, &ae) && ae != nil {
		return ae, true
	}
	return nil, false
}
