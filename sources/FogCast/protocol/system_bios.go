package protocol

import "slices"

// Neo Geo, N64, PlayStation, Mega CD, PC Engine CD, Dreamcast and Nintendo DS
// games are opened by the host itself, which needs the person's own BIOS
// beside them. Where the
// host's [firmware] setting for one is empty (as on every kit), the host
// reads it from the BIOS folder of that system's games folder
// (fogcast/system_bios.go); the games page and Settings name the files.

// SystemBIOSPart is one file a system's BIOS is made of. Names, when set,
// are the names the file must have (the first is the usual one); otherwise
// any file of one of Sizes fits.
type SystemBIOSPart struct {
	ID       string
	Label    string
	Names    []string
	Sizes    []int64
	Optional bool
}

// SystemBIOS is the BIOS one system's games need.
type SystemBIOS struct {
	System System
	// Cores are the cores that run these games.
	Cores []string
	Name  string
	Parts []SystemBIOSPart
	// Hint says where people usually have these files.
	Hint string
}

// SystemBIOSes lists the systems whose BIOS comes from the BIOS folder.
var SystemBIOSes = []SystemBIOS{
	{System: NeoGeoPlatform, Cores: []string{"mister.neogeo"}, Name: "Neo Geo", Hint: "all three are in MAME's neogeo.zip, which you can upload as it is",
		Parts: []SystemBIOSPart{
			{ID: "system", Label: "System ROM (MVS or AES)", Names: []string{"sp-s2.sp1", "neo-epo.sp1"}, Sizes: []int64{128 << 10}},
			{ID: "lo", Label: "LO ROM", Names: []string{"000-lo.lo"}, Sizes: []int64{64 << 10, 128 << 10}},
			{ID: "sfix", Label: "SFIX ROM", Names: []string{"sfix.sfix", "sfix.sfx"}, Sizes: []int64{128 << 10}},
		}},
	{System: N64Platform, Cores: []string{MisterN64Core}, Name: "N64",
		Parts: []SystemBIOSPart{
			{ID: "ntsc", Label: "NTSC boot ROM", Names: []string{"boot.rom", "pif.ntsc.rom"}, Sizes: []int64{2 << 10, 2<<10 - 64}},
			{ID: "pal", Label: "PAL boot ROM, for PAL games", Names: []string{"boot1.rom", "pif.pal.rom"}, Sizes: []int64{2 << 10, 2<<10 - 64}, Optional: true},
		}},
	{System: PsxPlatform, Cores: []string{MisterPsxCore}, Name: "PlayStation",
		Parts: []SystemBIOSPart{{ID: "bios", Label: "BIOS", Sizes: []int64{512 << 10}}}},
	{System: MegaCDPlatform, Cores: []string{MisterMegaCDCore}, Name: "Mega CD",
		Parts: []SystemBIOSPart{{ID: "bios", Label: "BIOS", Sizes: []int64{128 << 10}}}},
	{System: DreamcastPlatform, Cores: []string{DreamcastCore}, Name: "Dreamcast",
		Parts: []SystemBIOSPart{
			{ID: "bios", Label: "BIOS", Sizes: []int64{2 << 20}},
			{ID: "flash", Label: "flash, for your saved settings", Sizes: []int64{128 << 10}, Optional: true},
		}},
	{System: NDSPlatform, Cores: []string{NDSCore}, Name: "Nintendo DS",
		Parts: []SystemBIOSPart{
			{ID: "bios7", Label: "ARM7 BIOS", Names: []string{"bios7.bin"}, Sizes: []int64{NDSBIOS7Bytes}},
			{ID: "bios9", Label: "ARM9 BIOS", Names: []string{"bios9.bin"}, Sizes: []int64{NDSBIOS9Bytes}},
			{ID: "firmware", Label: "firmware", Names: []string{"firmware.bin"}, Sizes: []int64{NDSFirmwareBytes}},
		}},
	{System: PceCDPlatform, Cores: []string{"mister.pce", MisterFesPCECore}, Name: "PC Engine CD",
		Parts: []SystemBIOSPart{{ID: "card", Label: "System Card", Sizes: []int64{256 << 10}}}},
}

// SystemBIOSFor is the entry for system, if it has one.
func SystemBIOSFor(system System) (SystemBIOS, bool) {
	for _, spec := range SystemBIOSes {
		if spec.System == system {
			return spec, true
		}
	}
	return SystemBIOS{}, false
}

// SystemBIOSForCore is the entry whose core is coreID, if there is one.
func SystemBIOSForCore(coreID string) (SystemBIOS, bool) {
	for _, spec := range SystemBIOSes {
		if slices.Contains(spec.Cores, coreID) {
			return spec, true
		}
	}
	return SystemBIOS{}, false
}
