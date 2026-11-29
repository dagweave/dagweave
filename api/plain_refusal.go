package api

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type detailedError struct {
	plain  string
	detail string
}

func (e *detailedError) Error() string  { return e.plain }
func (e *detailedError) Detail() string { return e.detail }

var fieldWords = map[string]string{
	"params":               "parameter",
	"nodes":                "step",
	"edges":                "connection",
	"volumes":              "volume",
	"volumeClaimTemplates": "PVC template",
	"imagePullSecrets":     "image pull secret",
	"env":                  "environment variable",
	"hooks":                "hook",
	"artifacts":            "artifact",
	"withItems":            "item",
}

var (
	missingProperty    = regexp.MustCompile(`missing propert(?:y|ies) '([^']+)'`)
	additionalProperty = regexp.MustCompile(`additional propert(?:y|ies) '([^']+)'`)
)

func plainSchemaSentence(err error, doc []byte) string {
	var tree map[string]any
	_ = json.Unmarshal(doc, &tree)
	seen := map[string]bool{}
	var out []string
	for _, f := range collapseFaults(schemaFaults(err)) {
		places := f.places
		if len(places) == 0 {
			places = []string{""}
		}
		for _, p := range places {
			s := plainFault(tree, p, f.message)
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
			if len(out) == maxRefusalPlaces {
				return strings.Join(out, " ")
			}
		}
	}
	return strings.Join(out, " ")
}

func plainFault(tree map[string]any, path, message string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if segs[0] == "" {
		segs = nil
	}
	subject := ""
	if len(segs) >= 2 && segs[0] == "nodes" {
		if i, err := strconv.Atoi(segs[1]); err == nil {
			subject = fmt.Sprintf("Step '%s'", stepName(tree, i))
			segs = segs[2:]
		}
	}
	field := ""
	if m := missingProperty.FindStringSubmatch(message); m != nil {
		field = m[1]
	} else if n := len(segs); n > 0 && !isIndex(segs[n-1]) {
		field = segs[n-1]
		segs = segs[:n-1]
	}
	context := ""
	for i := len(segs) - 1; i >= 1; i-- {
		if n, err := strconv.Atoi(segs[i]); err == nil {
			context = fmt.Sprintf("%s %d", word(segs[i-1]), n+1)
			break
		}
	}
	owner := subject
	if owner == "" {
		owner = capitalise(context)
	}
	if owner == "" {
		owner = "The workflow"
	}
	if m := additionalProperty.FindStringSubmatch(message); m != nil {
		return fmt.Sprintf("%s has a setting Dagweave does not recognise (%s).", owner, m[1])
	}
	what := word(field)
	if what == "" {
		what = "value"
	}
	if missingProperty.MatchString(message) || strings.HasPrefix(message, "minLength") || strings.HasPrefix(message, "minItems") {
		switch {
		case subject != "" && context != "":
			return fmt.Sprintf("%s needs %s for %s.", subject, article(what), context)
		case subject != "":
			return fmt.Sprintf("%s needs %s.", subject, article(what))
		case context != "":
			return fmt.Sprintf("%s needs %s.", capitalise(context), article(what))
		}
		return fmt.Sprintf("The workflow needs %s.", article(what))
	}
	if context != "" {
		what += " of " + context
	}
	switch {
	case subject != "":
		return fmt.Sprintf("%s has %s that is not valid.", subject, article(what))
	case context != "" || field != "":
		return fmt.Sprintf("The workflow has %s that is not valid.", article(what))
	}
	return "Part of this workflow is not in a shape Dagweave can save."
}

func stepName(tree map[string]any, i int) string {
	nodes, _ := tree["nodes"].([]any)
	if i < 0 || i >= len(nodes) {
		return fmt.Sprintf("step %d", i+1)
	}
	n, _ := nodes[i].(map[string]any)
	for _, k := range []string{"name", "label", "id"} {
		if s, _ := n[k].(string); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return fmt.Sprintf("step %d", i+1)
}

func isIndex(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func word(field string) string {
	if w, ok := fieldWords[field]; ok {
		return w
	}
	var b strings.Builder
	for i, r := range field {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func article(w string) string {
	if w != "" && strings.ContainsRune("aeiou", rune(w[0])) {
		return "an " + w
	}
	return "a " + w
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
