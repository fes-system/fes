package rooms

import (
	"math"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// Ink contrast. A room theme pairs text tokens with the surfaces they are
// meant for (text on raised panels, label on the label bar), but rooms that
// draw one layout in every theme need a text colour that reads on each
// surface whichever theme is active. inkFor picks it from the theme's own
// colours by WCAG contrast ratio.

const (
	// inkMinContrast is the WCAG AA ratio for body text.
	inkMinContrast = 4.5
	// dimMinContrast is the AA ratio for large text: secondary lines may
	// drop to it before they fall back to the surface's main ink.
	dimMinContrast = 3.0
)

func relativeLuminance(c gfx.Color) float64 {
	channel := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}

// ContrastRatio is the WCAG contrast ratio of two colours.
func ContrastRatio(a, b gfx.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// hexContrast is contrastRatio of two #hex colours; an unreadable one
// counts as black.
func hexContrast(a, b string) float64 {
	ca, _ := ParseHexColor(a)
	cb, _ := ParseHexColor(b)
	return ContrastRatio(ca, cb)
}

// inkFor returns the first candidate that reaches min against every colour
// in surface (a gradient lists both ends). When none does it returns the
// candidate whose worst contrast is highest, or "" when min is not met and
// fallback is false.
func inkFor(surface []string, candidates []string, min float64, fallback bool) string {
	best, bestRatio := "", -1.0
	for _, c := range candidates {
		if c == "" {
			continue
		}
		worst := math.Inf(1)
		for _, s := range surface {
			worst = math.Min(worst, hexContrast(c, s))
		}
		if worst >= min {
			return c
		}
		if worst > bestRatio {
			best, bestRatio = c, worst
		}
	}
	if !fallback {
		return ""
	}
	return best
}
