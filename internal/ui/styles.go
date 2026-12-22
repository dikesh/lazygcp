package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/dikesh/lazygcp/internal/resource"
)

type theme struct {
	accent   color.Color
	accentBg color.Color
	fg       color.Color
	muted    color.Color
	subtle   color.Color
	border   color.Color
	surface  color.Color
	ok       color.Color
	warn     color.Color
	err      color.Color

	brandBadge   lipgloss.Style
	prodBadge    lipgloss.Style
	envBadge     lipgloss.Style
	roBadge      lipgloss.Style
	demoBadge    lipgloss.Style
	projectName  lipgloss.Style
	metaText     lipgloss.Style
	keyHint      lipgloss.Style
	tabActive    lipgloss.Style
	tabInactive  lipgloss.Style
	pane         lipgloss.Style
	paneFocused  lipgloss.Style
	tableHeader  lipgloss.Style
	rowSelected  lipgloss.Style
	rowNormal    lipgloss.Style
	sectionTitle lipgloss.Style
	fieldKey     lipgloss.Style
	fieldVal     lipgloss.Style
	actionKey    lipgloss.Style
	actionDanger lipgloss.Style
	statusBar    lipgloss.Style
	toastOK      lipgloss.Style
	toastErr     lipgloss.Style
	modalBox     lipgloss.Style
	modalDanger  lipgloss.Style
	cmdPreview   lipgloss.Style
}

func defaultTheme() theme {
	accent := lipgloss.Color("#7DCFFF")
	accentBg := lipgloss.Color("#1E3246")
	fg := lipgloss.Color("#E5E9F0")
	muted := lipgloss.Color("#8892A6")
	subtle := lipgloss.Color("#566074")
	border := lipgloss.Color("#363E4F")
	surface := lipgloss.Color("#222836")
	ok := lipgloss.Color("#9ECE6A")
	warn := lipgloss.Color("#E0AF68")
	errCol := lipgloss.Color("#F7768E")

	return theme{
		accent:   accent,
		accentBg: accentBg,
		fg:       fg,
		muted:    muted,
		subtle:   subtle,
		border:   border,
		surface:  surface,
		ok:       ok,
		warn:     warn,
		err:      errCol,

		brandBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11151E")).
			Background(accent).
			Padding(0, 1),
		prodBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11151E")).
			Background(errCol).
			Padding(0, 1),
		envBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent).
			Background(accentBg).
			Padding(0, 1),
		roBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11151E")).
			Background(warn).
			Padding(0, 1),
		demoBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11151E")).
			Background(lipgloss.Color("#BB9AF7")).
			Padding(0, 1),
		projectName: lipgloss.NewStyle().
			Bold(true).
			Foreground(fg),
		metaText: lipgloss.NewStyle().
			Foreground(muted),
		keyHint: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent).
			Background(accentBg).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(muted).
			Padding(0, 1),
		pane: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(border),
		paneFocused: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent),
		tableHeader: lipgloss.NewStyle().
			Bold(true).
			Foreground(muted),
		rowSelected: lipgloss.NewStyle().
			Bold(true).
			Foreground(fg).
			Background(surface),
		rowNormal: lipgloss.NewStyle().
			Foreground(fg),
		sectionTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		fieldKey: lipgloss.NewStyle().
			Foreground(muted),
		fieldVal: lipgloss.NewStyle().
			Foreground(fg),
		actionKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		actionDanger: lipgloss.NewStyle().
			Bold(true).
			Foreground(errCol),
		statusBar: lipgloss.NewStyle().
			Foreground(muted),
		toastOK: lipgloss.NewStyle().
			Bold(true).
			Foreground(ok),
		toastErr: lipgloss.NewStyle().
			Bold(true).
			Foreground(errCol),
		modalBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Padding(1, 2),
		modalDanger: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(errCol).
			Padding(1, 2),
		cmdPreview: lipgloss.NewStyle().
			Foreground(subtle),
	}
}

func (t theme) statusStyle(tone resource.StatusTone) lipgloss.Style {
	switch tone {
	case resource.ToneOK:
		return lipgloss.NewStyle().Foreground(t.ok)
	case resource.ToneWarn:
		return lipgloss.NewStyle().Foreground(t.warn)
	case resource.ToneErr:
		return lipgloss.NewStyle().Foreground(t.err)
	default:
		return lipgloss.NewStyle().Foreground(t.muted)
	}
}

func (t theme) statusDot(tone resource.StatusTone) string {
	switch tone {
	case resource.ToneOK:
		return "●"
	case resource.ToneWarn:
		return "▲"
	case resource.ToneErr:
		return "✖"
	default:
		return "○"
	}
}
