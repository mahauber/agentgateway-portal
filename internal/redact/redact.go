// Package redact keeps key values and credentials out of the logs.
package redact

import (
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"strings"
)

// Mask replaces what the package hides.
const Mask = "[redacted]"

var keyValue = regexp.MustCompile(`vk-[A-Za-z0-9_-]{43,}`)

var sensitive = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
}

// Text returns s with every virtual key value replaced by Mask.
func Text(s string) string {
	return keyValue.ReplaceAllLiteralString(s, Mask)
}

// ReplaceAttr is an slog.HandlerOptions.ReplaceAttr that masks the values of attributes named
// Authorization, Proxy-Authorization, Cookie or Set-Cookie in any case, the same headers inside an
// http.Header, and every virtual key value in any other attribute, the message included.
func ReplaceAttr(_ []string, a slog.Attr) slog.Attr {
	if sensitive[strings.ToLower(a.Key)] {
		return slog.String(a.Key, Mask)
	}

	a.Value = value(a.Value)

	return a
}

func value(v slog.Value) slog.Value {
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(Text(v.String()))
	case slog.KindAny:
		return anyValue(v.Any())
	case slog.KindBool, slog.KindDuration, slog.KindFloat64, slog.KindInt64, slog.KindTime, slog.KindUint64,
		slog.KindGroup, slog.KindLogValuer:
		return v
	}

	return v
}

func anyValue(v any) slog.Value {
	switch t := v.(type) {
	case http.Header:
		return slog.AnyValue(header(t))
	case map[string][]string:
		return slog.AnyValue(map[string][]string(header(t)))
	case []byte:
		if s := string(t); keyValue.MatchString(s) {
			return slog.StringValue(Text(s))
		}
	case error:
		if s := t.Error(); keyValue.MatchString(s) {
			return slog.StringValue(Text(s))
		}
	default:
		if s := fmt.Sprintf("%+v", t); keyValue.MatchString(s) {
			return slog.StringValue(Text(s))
		}
	}

	return slog.AnyValue(v)
}

func header(h http.Header) http.Header {
	out := maps.Clone(h)

	for k, vs := range out {
		if sensitive[strings.ToLower(k)] {
			out[k] = []string{Mask}

			continue
		}

		masked := make([]string, len(vs))
		for i, s := range vs {
			masked[i] = Text(s)
		}

		out[k] = masked
	}

	return out
}
