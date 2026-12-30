package flashsetup

import (
	"os"
	"path/filepath"
	"time"
)

// pattern lists on and off times, in turn, for one round.
func (v View) pattern() []time.Duration {
	const short, long = 100 * time.Millisecond, time.Second
	switch {
	case v.Working:
		return []time.Duration{short, short}
	case v.State == Installed:
		return []time.Duration{long, 0}
	case v.State == Factory || v.State == Interrupted || v.State == Unknown && v.CanInstall:
		return []time.Duration{long, long}
	case v.State == "":
		return []time.Duration{short, 2 * long}
	default: // three short flashes, then a pause
		return []time.Duration{2 * short, 2 * short, 2 * short, 2 * short, 2 * short, 2 * long}
	}
}

// Blink shows the page's state on one of the kernel's lights until stop closes.
// A missing light is not an error: the page says the same.
func Blink(directory string, page *Page, stop <-chan struct{}) {
	_ = os.WriteFile(filepath.Join(directory, "trigger"), []byte("none"), 0)
	for {
		for i, length := range page.Now().pattern() {
			value := "1"
			if i%2 == 1 {
				value = "0"
			}
			if length == 0 {
				continue
			}
			_ = os.WriteFile(filepath.Join(directory, "brightness"), []byte(value), 0)
			select {
			case <-stop:
				return
			case <-time.After(length):
			}
		}
	}
}
