package ui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"google.golang.org/api/googleapi"
)

// FriendlyError is a structured, human-readable representation of a GCP/API error.
type FriendlyError struct {
	Title   string
	Detail  string
	HintCmd string
	URL     string
	IsWarn  bool // true for non-fatal states like API disabled
}

// ParseGCPError extracts concise user-facing fields from *googleapi.Error (stripping raw Details JSON).
func ParseGCPError(err error, project string) FriendlyError {
	if err == nil {
		return FriendlyError{}
	}

	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		reason, service, serviceTitle, activationURL := extractErrorInfo(gerr)

		if reason == "SERVICE_DISABLED" || hasErrorReason(gerr, "accessNotConfigured") {
			title := "API not enabled"
			switch {
			case serviceTitle != "" && service != "":
				title = fmt.Sprintf("API not enabled: %s (%s)", serviceTitle, service)
			case serviceTitle != "":
				title = "API not enabled: " + serviceTitle
			case service != "":
				title = "API not enabled: " + service
			}
			cmd := ""
			if service != "" {
				cmd = "gcloud services enable " + service
				if project != "" {
					cmd += " --project=" + project
				}
			}
			return FriendlyError{
				Title:   title,
				Detail:  "This API is disabled in the active project.",
				HintCmd: cmd,
				URL:     activationURL,
				IsWarn:  true,
			}
		}

		if gerr.Code == 401 {
			return FriendlyError{
				Title:   "Authentication required (401)",
				Detail:  cleanMessage(gerr.Message),
				HintCmd: "gcloud auth login",
			}
		}

		if gerr.Code == 403 {
			return FriendlyError{
				Title:  "Permission denied (403)",
				Detail: cleanMessage(gerr.Message),
			}
		}

		return FriendlyError{
			Title:  fmt.Sprintf("GCP API error (%d)", gerr.Code),
			Detail: cleanMessage(gerr.Message),
		}
	}

	msg := err.Error()
	low := strings.ToLower(msg)
	if strings.Contains(low, "reauth") || strings.Contains(low, "invalid_grant") || strings.Contains(low, "token expired") {
		return FriendlyError{
			Title:   "Credentials expired",
			Detail:  cleanMessage(msg),
			HintCmd: "gcloud auth login",
		}
	}
	return FriendlyError{
		Title:  "Request failed",
		Detail: cleanMessage(msg),
	}
}

// ShortGCPError returns a single-line summary suitable for footer toasts.
func ShortGCPError(err error, project string) string {
	fe := ParseGCPError(err, project)
	if fe.Detail != "" && !fe.IsWarn {
		return fe.Title + ": " + fe.Detail
	}
	return fe.Title
}

// RenderErrorBlock renders a clean, width-bounded, height-bounded error notice
// that never overflows its pane or pushes the footer off screen.
func RenderErrorBlock(err error, project string, width, maxRows int, th theme) string {
	fe := ParseGCPError(err, project)
	availW := max(20, width-4)

	titleStyle := th.toastErr
	if fe.IsWarn {
		titleStyle = lipgloss.NewStyle().Foreground(th.warn).Bold(true)
	}

	var lines []string
	lines = append(lines, "")
	for _, wl := range wrapText(fe.Title, availW) {
		lines = append(lines, "  "+titleStyle.Render(wl))
	}
	if fe.Detail != "" {
		lines = append(lines, "")
		for _, wl := range wrapText(fe.Detail, availW) {
			lines = append(lines, "  "+th.fieldVal.Render(wl))
		}
	}
	if fe.HintCmd != "" {
		lines = append(lines, "")
		lines = append(lines, "  "+th.fieldKey.Render("Enable / fix via CLI:"))
		lines = append(lines, "    "+th.actionKey.Render(TruncateCell(fe.HintCmd, max(16, availW-2))))
	}
	if fe.URL != "" {
		lines = append(lines, "")
		lines = append(lines, "  "+th.fieldKey.Render("Console:"))
		lines = append(lines, "    "+th.metaText.Render(TruncateCell(fe.URL, max(16, availW-2))))
	}
	lines = append(lines, "")
	lines = append(lines, "  "+th.metaText.Render("Press `r` to retry or `p` to switch project."))

	if maxRows > 0 && len(lines) > maxRows {
		lines = lines[:maxRows]
	}
	return strings.Join(lines, "\n")
}

func extractErrorInfo(gerr *googleapi.Error) (reason, service, serviceTitle, activationURL string) {
	for _, raw := range gerr.Details {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if r, ok := m["reason"].(string); ok && r != "" && reason == "" {
			reason = r
		}
		if meta, ok := m["metadata"].(map[string]any); ok {
			if v, ok := meta["service"].(string); ok && v != "" && service == "" {
				service = v
			}
			if v, ok := meta["serviceTitle"].(string); ok && v != "" && serviceTitle == "" {
				serviceTitle = v
			}
			if v, ok := meta["activationUrl"].(string); ok && v != "" && activationURL == "" {
				activationURL = v
			}
		}
		if links, ok := m["links"].([]any); ok && activationURL == "" {
			for _, l := range links {
				if lm, ok := l.(map[string]any); ok {
					if u, ok := lm["url"].(string); ok && u != "" {
						activationURL = u
						break
					}
				}
			}
		}
	}
	return reason, service, serviceTitle, activationURL
}

func hasErrorReason(gerr *googleapi.Error, reason string) bool {
	for _, item := range gerr.Errors {
		if item.Reason == reason {
			return true
		}
	}
	return false
}

func cleanMessage(s string) string {
	if idx := strings.Index(s, "\nDetails:"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func wrapText(s string, width int) []string {
	if width <= 8 || len(s) <= width {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur := words[0]
	for _, w := range words[1:] {
		if len(cur)+1+len(w) <= width {
			cur += " " + w
		} else {
			lines = append(lines, cur)
			cur = w
		}
	}
	lines = append(lines, cur)
	return lines
}
