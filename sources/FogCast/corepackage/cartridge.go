package corepackage

// TakesCartridge says whether a package boots a single cartridge image that
// a kit can bind into a generated library entry: a format-3 style cartridge
// ROM, or required blob media (MiSTer ports and applications). Packages that
// declare their cartridge in the multi-ROM list (format 4, which also needs a
// BIOS) are not covered.
func TakesCartridge(d Descriptor) bool {
	if d.ROM != nil && d.ROM.Role == "cartridge" {
		return true
	}
	for _, iface := range d.Interfaces {
		if iface.ID == "fes.media.blob" && iface.Major == 1 && iface.Required {
			return true
		}
	}
	return false
}
