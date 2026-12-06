package rooms

// testReleased is the release plan as the official catalog publishes it
// (config/catalog-v2/official.toml): v1 and v2 cores. Tenfoot supplies the
// real answer from each installed core's saved catalog entry.
func testReleased(coreID string) bool {
	switch coreID {
	case "fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500",
		"fes.spectrum", "fes.spectrum128", "fes.spectrum-plus3", "fes.pentagon",
		"fes.c64", "fes.atari-st", "fes.pc386", "fes.pcxt-dos":
		return true
	default:
		return false
	}
}
