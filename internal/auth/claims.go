package auth

import (
	"net/mail"
	"slices"
	"strings"
)

func lookup(claims map[string]any, path string) (any, bool) {
	var cur any = claims

	for part := range strings.SplitSeq(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}

	return cur, true
}

func holds(claims map[string]any, path, want string) bool {
	v, ok := lookup(claims, path)
	if !ok || want == "" {
		return false
	}

	switch t := v.(type) {
	case string:
		return t == want
	case []any:
		return slices.ContainsFunc(t, func(e any) bool { s, ok := e.(string); return ok && s == want })
	default:
		return false
	}
}

func text(claims map[string]any, path string) string {
	v, _ := lookup(claims, path)
	s, _ := v.(string)

	return s
}

func email(claims map[string]any, verifiedClaim string, trustUnverified bool) string {
	addr := text(claims, "email")

	if state := verification(claims, verifiedClaim); state == refused || state == unstated && !trustUnverified {
		return ""
	}

	if a, err := mail.ParseAddress(addr); err != nil || a.Address != addr {
		return ""
	}

	return addr
}

type verificationState int

const (
	unstated verificationState = iota
	verified
	refused
)

func verification(claims map[string]any, path string) verificationState {
	v, ok := lookup(claims, path)
	if !ok || v == nil {
		return unstated
	}

	switch v {
	case true, "true":
		return verified
	default:
		return refused
	}
}

func texts(claims map[string]any, path string) []string {
	v, _ := lookup(claims, path)

	switch t := v.(type) {
	case string:
		if t != "" {
			return []string{t}
		}
	case []any:
		var out []string

		for _, e := range t {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}

		return out
	}

	return nil
}
