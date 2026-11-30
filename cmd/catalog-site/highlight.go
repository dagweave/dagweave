package main

import (
	"html/template"
	"regexp"
	"strings"
)

var inlineCode = regexp.MustCompile("`([^`]+)`")

// prose escapes catalog text and shows `code` spans as <code>.
func prose(s string) template.HTML {
	return template.HTML(inlineCode.ReplaceAllString(template.HTMLEscapeString(s), "<code>$1</code>"))
}

// plain drops the backticks, for attributes and meta tags.
func plain(s string) string { return strings.ReplaceAll(s, "`", "") }

var yamlKey = regexp.MustCompile(`^(\s*(?:- )?)([A-Za-z0-9_.$/-]+)(:)(\s|$)`)

// highlight escapes text and marks keys (k), quoted strings (s) and comments (c) in YAML,
// or comments only in shell. A comment starts at a # that opens the line or follows white
// space and is not inside quotes, so git contexts such as repo.git#main and image tags
// are left alone.
func highlight(lang, text string) template.HTML {
	var b strings.Builder
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		code, comment := splitComment(line)
		if lang == "yaml" {
			if m := yamlKey.FindStringSubmatchIndex(code); m != nil {
				b.WriteString(template.HTMLEscapeString(code[:m[4]]))
				b.WriteString(span("k", code[m[4]:m[5]]))
				b.WriteString(":")
				code = code[m[7]:]
			}
			b.WriteString(markStrings(code))
		} else {
			b.WriteString(template.HTMLEscapeString(code))
		}
		if comment != "" {
			b.WriteString(span("c", comment))
		}
	}
	b.WriteByte('\n')
	return template.HTML(b.String())
}

func span(class, s string) string {
	return "<span class=\"" + class + "\">" + template.HTMLEscapeString(s) + "</span>"
}

// splitComment cuts a line at the first # that starts a comment.
func splitComment(line string) (code, comment string) {
	var q byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case q != 0:
			if c == '\\' && q == '"' {
				i++
			} else if c == q {
				q = 0
			}
		case (c == '"' || c == '\'') && quoteCloses(line, i):
			q = c
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
			return line[:i], line[i:]
		}
	}
	return line, ""
}

// quoteCloses is true when the quote at i opens a quoted string: it follows a separator and
// has a partner later on the line, so an apostrophe in prose is not taken for one.
func quoteCloses(line string, i int) bool {
	if i > 0 && !strings.ContainsRune(" \t:[,-({=", rune(line[i-1])) {
		return false
	}
	return strings.IndexByte(line[i+1:], line[i]) >= 0
}

// markStrings escapes s and wraps each quoted string in a span.
func markStrings(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if (c == '"' || c == '\'') && quoteCloses(s, i) {
			j := i + 1
			for j < len(s) && s[j] != c {
				if s[j] == '\\' && c == '"' {
					j++
				}
				j++
			}
			if j < len(s) {
				b.WriteString(span("s", s[i:j+1]))
				i = j + 1
				continue
			}
		}
		j := i + 1
		for j < len(s) && s[j] != '"' && s[j] != '\'' {
			j++
		}
		b.WriteString(template.HTMLEscapeString(s[i:j]))
		i = j
	}
	return b.String()
}
