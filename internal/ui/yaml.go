package ui

import (
	"encoding/json"
	"strings"

	"charm.land/lipgloss/v2"
	"gopkg.in/yaml.v3"
)

// FormatYAML marshals any GCP SDK struct or map into clean, syntax-highlighted YAML.
// It normalizes through JSON first so Google SDK `json:"...,omitempty"` tags apply cleanly.
func FormatYAML(v any, th theme) (raw string, highlighted string, err error) {
	if v == nil {
		return "(no details)", th.metaText.Render("(no details)"), nil
	}
	var normalized any
	if jb, jerr := json.Marshal(v); jerr == nil {
		if uerr := json.Unmarshal(jb, &normalized); uerr != nil {
			normalized = v
		}
	} else {
		normalized = v
	}

	yb, err := yaml.Marshal(normalized)
	if err != nil {
		return "", "", err
	}
	raw = strings.TrimRight(string(yb), "\n")
	return raw, highlightYAML(raw, th), nil
}

func highlightYAML(s string, th theme) string {
	keyStyle := lipgloss.NewStyle().Foreground(th.accent).Bold(true)
	strStyle := lipgloss.NewStyle().Foreground(th.ok)
	numStyle := lipgloss.NewStyle().Foreground(th.warn)
	boolStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#BB9AF7"))
	nullStyle := lipgloss.NewStyle().Foreground(th.muted)
	dashStyle := lipgloss.NewStyle().Foreground(th.subtle)

	lines := strings.Split(s, "\n")
	out := make([]string, len(lines))
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		indent := line[:len(line)-len(trimmed)]

		prefix := ""
		rest := trimmed
		if strings.HasPrefix(rest, "- ") {
			prefix = dashStyle.Render("- ")
			rest = rest[2:]
		}

		if k, val, ok := strings.Cut(rest, ":"); ok && !strings.HasPrefix(rest, `"`) && !strings.HasPrefix(rest, "'") {
			if val == "" {
				out[i] = indent + prefix + keyStyle.Render(k) + dashStyle.Render(":")
			} else if strings.HasPrefix(val, " ") {
				out[i] = indent + prefix + keyStyle.Render(k) + dashStyle.Render(": ") + colorYAMLValue(val[1:], strStyle, numStyle, boolStyle, nullStyle)
			} else {
				out[i] = indent + prefix + colorYAMLValue(rest, strStyle, numStyle, boolStyle, nullStyle)
			}
		} else {
			out[i] = indent + prefix + colorYAMLValue(rest, strStyle, numStyle, boolStyle, nullStyle)
		}
	}
	return strings.Join(out, "\n")
}

func colorYAMLValue(val string, strStyle, numStyle, boolStyle, nullStyle lipgloss.Style) string {
	switch val {
	case "true", "false":
		return boolStyle.Render(val)
	case "null", "~", "{}", "[]":
		return nullStyle.Render(val)
	}
	if isNumeric(val) {
		return numStyle.Render(val)
	}
	return strStyle.Render(val)
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	dots := 0
	for i, r := range s {
		if i == 0 && (r == '-' || r == '+') {
			continue
		}
		if r == '.' {
			dots++
			if dots > 1 {
				return false
			}
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != "-" && s != "+" && s != "."
}

// ExtractYAMLValue extracts the value from YAML line `idx` for single-value yanking (`y`).
// For `key: value` lines it returns `(key, unquotedValue)`.
// For `- scalar` list items it returns `("item", unquotedScalar)`.
// For mapping headers (`key:`) with nested indented lines below, it returns `(key, nestedBlock)`.
func ExtractYAMLValue(lines []string, idx int) (label string, value string) {
	if idx < 0 || idx >= len(lines) {
		return "", ""
	}
	line := lines[idx]
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	if trimmed == "" {
		return "", ""
	}

	rest := trimmed
	isList := false
	if strings.HasPrefix(rest, "- ") {
		isList = true
		rest = rest[2:]
	}

	if k, v, ok := strings.Cut(rest, ":"); ok && !strings.HasPrefix(rest, `"`) && !strings.HasPrefix(rest, "'") {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if val != "" && val != "|" && val != "|-" && val != ">" && val != ">-" {
			return key, unquoteYAML(val)
		}
		// Block scalar or nested mapping/list: gather subsequent more-indented lines.
		var block []string
		minChildIndent := -1
		for j := idx + 1; j < len(lines); j++ {
			next := lines[j]
			nt := strings.TrimLeft(next, " ")
			if nt == "" {
				block = append(block, "")
				continue
			}
			ni := len(next) - len(nt)
			if ni <= indent {
				break
			}
			if minChildIndent == -1 || ni < minChildIndent {
				minChildIndent = ni
			}
			block = append(block, next)
		}
		if len(block) > 0 && minChildIndent > 0 {
			for i, b := range block {
				if len(b) >= minChildIndent {
					block[i] = b[minChildIndent:]
				}
			}
			return key, strings.TrimRight(strings.Join(block, "\n"), "\n")
		}
		return key, key
	}

	if isList {
		return "item", unquoteYAML(strings.TrimSpace(rest))
	}
	return "line", unquoteYAML(strings.TrimSpace(rest))
}

func unquoteYAML(s string) string {
	if len(s) >= 2 {
		if s[0] == '"' && s[len(s)-1] == '"' {
			inner := s[1 : len(s)-1]
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
			return inner
		}
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
		}
	}
	return s
}
