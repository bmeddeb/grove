package document

import "strings"

const (
	twipsPerInch = 1440
	maxPageTwips = 22 * twipsPerInch
)

// PageSetup configures a uniform page layout and running text. One twip is
// 1/1440 inch. Width greater than height represents landscape orientation.
type PageSetup struct {
	WidthTwips        int    `json:"widthTwips"`
	HeightTwips       int    `json:"heightTwips"`
	MarginTopTwips    int    `json:"marginTopTwips,omitempty"`
	MarginRightTwips  int    `json:"marginRightTwips,omitempty"`
	MarginBottomTwips int    `json:"marginBottomTwips,omitempty"`
	MarginLeftTwips   int    `json:"marginLeftTwips,omitempty"`
	Header            string `json:"header,omitempty"`
	Footer            string `json:"footer,omitempty"`
}

// DefaultPageSetup returns portrait Letter paper with one-inch margins.
func DefaultPageSetup() PageSetup {
	return PageSetup{
		WidthTwips: 12240, HeightTwips: 15840,
		MarginTopTwips: twipsPerInch, MarginRightTwips: twipsPerInch,
		MarginBottomTwips: twipsPerInch, MarginLeftTwips: twipsPerInch,
	}
}

// ValidatePageSetup checks page geometry and allows nil for the default setup.
func ValidatePageSetup(p *PageSetup) error {
	return validatePageSetup(p, CodeInvalidSchema)
}

func validatePageSetup(p *PageSetup, code string) error {
	if p == nil {
		return nil
	}
	if p.WidthTwips < twipsPerInch || p.WidthTwips > maxPageTwips ||
		p.HeightTwips < twipsPerInch || p.HeightTwips > maxPageTwips {
		return errf(code, "page dimensions must be between %d and %d twips", twipsPerInch, maxPageTwips)
	}
	if !hasRoomForContent(p.WidthTwips, p.MarginLeftTwips, p.MarginRightTwips) ||
		!hasRoomForContent(p.HeightTwips, p.MarginTopTwips, p.MarginBottomTwips) {
		return errf(code, "page margins must be nonnegative and leave room for content")
	}
	return nil
}

func hasRoomForContent(dimension, first, second int) bool {
	return first >= 0 && first < dimension && second >= 0 && second < dimension-first
}

func normalizePageText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ToValidUTF8(text, "\uFFFD")
	// Keep running text representable in both HTML and WordprocessingML.
	return strings.Map(func(r rune) rune {
		if (r < ' ' && r != '\n' && r != '\t') || r == '\uFFFE' || r == '\uFFFF' {
			return '\uFFFD'
		}
		return r
	}, text)
}
