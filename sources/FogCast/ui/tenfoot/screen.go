package tenfoot

// Screen is the launcher's drawing area: the window size, the safe-area
// insets inside it, and the header and footer bands the launcher's own
// overlays keep clear.
type Screen struct {
	HeaderHeight int
	FooterHeight int
	Width        int
	Height       int
	Safe         SafeArea
}

const (
	defaultHeaderHeight = 116
	defaultFooterHeight = 120
)

// Layout records a new window size.
func (s *Screen) Layout(width, height int) {
	if s.HeaderHeight <= 0 {
		s.HeaderHeight = defaultHeaderHeight
	}
	if s.FooterHeight <= 0 {
		s.FooterHeight = defaultFooterHeight
	}
	s.Width = width
	s.Height = height
}
