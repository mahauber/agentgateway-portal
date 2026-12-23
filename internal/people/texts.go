package people

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	removed   = "[removed]"
	shortTerm = 4
)

var emailPattern = regexp.MustCompile(`[^\s@<>()\[\]{}"',;:]+@[^\s@<>()\[\]{}"',;:]*[\p{L}\p{N}]`)

type texts struct {
	all    []*string
	own    []string
	others []string
}

func (t *texts) keep(s string) *string {
	if s == "" {
		return nil
	}

	t.all = append(t.all, &s)

	return &s
}

func (t *texts) isOwn(terms ...string) {
	for _, s := range terms {
		if s != "" && !containsFold(t.own, s) {
			t.own = append(t.own, s)
		}
	}
}

func (t *texts) isOther(terms ...string) {
	t.others = append(t.others, terms...)
}

func (t *texts) joined() string {
	seen := map[string]bool{}

	var b strings.Builder

	for _, s := range t.all {
		if !seen[*s] {
			seen[*s] = true

			b.WriteString(*s)
			b.WriteByte('\n')
		}
	}

	return b.String()
}

func (t *texts) removeOthers() {
	text := strings.ToLower(t.joined())
	terms := slices.Clone(t.own)

	slices.Sort(t.others)

	for _, s := range slices.Compact(t.others) {
		if utf8.RuneCountInString(s) > 1 && strings.Contains(text, strings.ToLower(s)) && !containsFold(t.own, s) {
			terms = append(terms, s)
		}
	}

	slices.SortStableFunc(terms, func(a, b string) int { return len(b) - len(a) })

	for i, s := range terms {
		terms[i] = regexp.QuoteMeta(s)
	}

	var pattern *regexp.Regexp
	if len(terms) > 0 {
		pattern = regexp.MustCompile(`(?i)(?:` + strings.Join(terms, "|") + `)`)
	}

	for _, s := range t.all {
		*s = t.without(*s, pattern)
	}
}

func (t *texts) without(s string, others *regexp.Regexp) string {
	s = emailPattern.ReplaceAllStringFunc(s, func(email string) string {
		if containsFold(t.own, email) {
			return email
		}

		return removed
	})

	if others == nil {
		return s
	}

	var b strings.Builder

	end := 0

	for _, m := range others.FindAllStringIndex(s, -1) {
		b.WriteString(s[end:m[0]])

		if found := s[m[0]:m[1]]; containsFold(t.own, found) || utf8.RuneCountInString(found) < shortTerm && !alone(s, m[0], m[1]) {
			b.WriteString(found)
		} else {
			b.WriteString(removed)
		}

		end = m[1]
	}

	return b.String() + s[end:]
}

func alone(s string, from, to int) bool {
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	after, _ := utf8.DecodeRuneInString(s[to:])

	return !inWord(before) && !inWord(after)
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(e string) bool { return strings.EqualFold(e, s) })
}
