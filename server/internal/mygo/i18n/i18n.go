// Package i18n is the part of mygo-music's i18n that its plugins need: which
// language the app speaks.
package i18n

import "sync/atomic"

const (
	English = "en"
	Chinese = "zh-CN"
)

// Languages are those a plugin may have translations for.
var Languages = []struct{ Code, Name string }{
	{English, "English"},
	{Chinese, "简体中文"},
}

var language atomic.Value

// SetLanguage says which language to speak.
func SetLanguage(code string) { language.Store(code) }

// Language is the one spoken now, English until it's set.
func Language() string {
	if l, ok := language.Load().(string); ok {
		return l
	}
	return English
}
