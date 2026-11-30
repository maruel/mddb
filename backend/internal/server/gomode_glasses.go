// Projects page Markdown into plain text and section positions for Go Mode glasses.

package server

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gomodedev/gomode"
)

// glassesContentBytes bounds the Markdown read for the glasses to the window
// node_read returns. The client scrolls the text a line per swipe and shows at
// most 65536 characters of it.
const glassesContentBytes = mcpContentPageSize

// mdLink matches a Markdown link or image; the glasses show its text alone.
var mdLink = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)

// mdEmphasis lists the inline Markdown markers the glasses drop. Single "*"
// and "_" stay: they are as often part of a word as emphasis.
var mdEmphasis = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "")

type glassesPage struct {
	lines []string
	// starts records the display lines that a forward input can jump to.
	// Section zero starts at the beginning and includes any introduction.
	starts []int
	cut    bool
}

// renderGlassesPage removes block markers and inline emphasis, preserves code
// lines and the text of links and images, and collapses runs of blank lines.
// An ATX heading outside a code block starts a new section when it follows
// visible text. If the read window is cut, its partial last line is discarded
// when possible and displayed text ends with an ellipsis.
func renderGlassesPage(markdown string, cut bool) glassesPage {
	lines := strings.Split(markdown, "\n")
	if cut && len(lines) > 1 {
		lines = lines[:len(lines)-1]
	}
	p := glassesPage{cut: cut, lines: make([]string, 0, len(lines))}
	hasText := false
	fence := ""
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(t, fence) && strings.Trim(t[len(fence):], fence[:1]) == "" {
				fence = ""
				continue
			}
			t = strings.TrimRightFunc(line, unicode.IsSpace)
			p.lines = append(p.lines, t)
			hasText = hasText || t != ""
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:len(t)-len(strings.TrimLeft(t, t[:1]))]
			continue
		}
		if isTableDelimiter(t) {
			continue
		}
		t, heading := glassesLine(t)
		if t == "" && (len(p.lines) == 0 || p.lines[len(p.lines)-1] == "") {
			continue
		}
		if heading && t != "" && hasText {
			// A heading is indented by fewer than four spaces. A leading
			// tab reaches the fourth column and starts indented code.
			s := strings.TrimLeft(line, " ")
			if len(line)-len(s) < 4 && strings.HasPrefix(s, "#") {
				p.starts = append(p.starts, len(p.lines))
			}
		}
		p.lines = append(p.lines, t)
		hasText = hasText || t != ""
	}
	return p
}

func (p *glassesPage) text(section int) string {
	start := 0
	if section > 0 {
		start = p.starts[section-1]
	}
	t := strings.TrimSpace(strings.Join(p.lines[start:], "\n"))
	if p.cut && t != "" {
		t += "…"
	}
	return t
}

func (p *glassesPage) inputs(section int, available []gomode.Input) []gomode.Input {
	var inputs []gomode.Input
	if section > 0 && slices.Contains(available, gomode.InputNo) {
		inputs = append(inputs, gomode.InputNo)
	}
	if section < len(p.starts) && slices.Contains(available, gomode.InputYes) {
		inputs = append(inputs, gomode.InputYes)
	}
	return inputs
}

// glassesLine is one trimmed Markdown line outside a code block as plain
// text; a rule becomes a blank line.
func glassesLine(t string) (text string, heading bool) {
	if isThematicBreak(t) {
		return "", false
	}
	for strings.HasPrefix(t, ">") {
		t = strings.TrimSpace(t[1:])
	}
	if h := strings.TrimLeft(t, "#"); len(t)-len(h) <= 6 && h != t && (h == "" || h[0] == ' ') {
		t = strings.TrimSpace(h)
		heading = true
	}
	for _, bullet := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(t, bullet); ok {
			switch {
			case strings.HasPrefix(rest, "[ ] "), strings.HasPrefix(rest, "[x] "), strings.HasPrefix(rest, "[X] "):
				t = "[" + strings.ToLower(rest[1:2]) + "]" + rest[3:]
			default:
				t = "- " + rest
			}
			break
		}
	}
	t = mdLink.ReplaceAllString(t, "$1")
	return strings.TrimSpace(mdEmphasis.Replace(t)), heading
}

// isThematicBreak reports whether t is a Markdown rule: three or more of the
// same "-", "*", or "_", with optional spaces.
func isThematicBreak(t string) bool {
	s := strings.ReplaceAll(t, " ", "")
	return len(s) >= 3 && strings.Trim(s, s[:1]) == "" && strings.ContainsAny(s[:1], "-*_")
}

// isTableDelimiter reports whether t is the delimiter row of a Markdown table,
// such as "|---|:--:|".
func isTableDelimiter(t string) bool {
	return strings.HasPrefix(t, "|") && strings.Trim(t, "|-: ") == "" && strings.Contains(t, "-")
}
