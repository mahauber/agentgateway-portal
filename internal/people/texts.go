package people

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	removed   = "[removed]"
	shortTerm = 4
)

var emailPattern = regexp.MustCompile(`[^\s@<>()\[\]{}"',;:]+@[^\s@<>()\[\]{}"',;:]*[\p{L}\p{N}]`)

type texts struct {
	all    []*string
	names  []*string
	own    []string
	others []string
}

func (t *texts) keepName(s string) *string {
	if s == "" {
		return nil
	}

	t.names = append(t.names, &s)

	return &s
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
	t.others = append(t.others, without(terms, isErased)...)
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

type term struct {
	folded []rune
	own    bool
}

func (t *texts) removeOthers() {
	text := string(fold(t.joined()))

	terms := make([]term, 0, len(t.own))
	for _, s := range t.own {
		terms = append(terms, term{folded: fold(s), own: true})
	}

	slices.Sort(t.others)

	for _, s := range slices.Compact(t.others) {
		if folded := fold(s); len(folded) > 1 && strings.Contains(text, string(folded)) {
			terms = append(terms, term{folded: folded})
		}
	}

	slices.SortStableFunc(terms, func(a, b term) int { return len(b.folded) - len(a.folded) })

	for _, s := range t.all {
		*s = t.without(*s, terms)
	}

	for _, s := range t.names {
		if !containsFold(t.own, *s) {
			*s = removed
		}
	}
}

func (t *texts) without(s string, terms []term) string {
	s = emailPattern.ReplaceAllStringFunc(s, func(email string) string {
		if containsFold(t.own, email) {
			return email
		}

		return removed
	})

	text, folded := []rune(s), fold(s)

	var b strings.Builder

	for at := 0; at < len(text); {
		i := slices.IndexFunc(terms, func(x term) bool {
			return hasPrefix(folded[at:], x.folded) && (x.own || len(x.folded) >= shortTerm || alone(text, at, at+len(x.folded)))
		})

		if i < 0 {
			b.WriteRune(text[at])

			at++

			continue
		}

		end := at + len(terms[i].folded)
		if terms[i].own {
			b.WriteString(string(text[at:end]))
		} else {
			b.WriteString(removed)
		}

		at = end
	}

	return b.String()
}

func fold(s string) []rune {
	out := []rune(s)
	for i, r := range out {
		out[i] = unicode.ToLower(r)
	}

	return out
}

func hasPrefix(text, prefix []rune) bool {
	return len(text) >= len(prefix) && slices.Equal(text[:len(prefix)], prefix)
}

func alone(text []rune, from, to int) bool {
	return (from == 0 || !inWord(text[from-1])) && (to == len(text) || !inWord(text[to]))
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(e string) bool { return strings.EqualFold(e, s) })
}
