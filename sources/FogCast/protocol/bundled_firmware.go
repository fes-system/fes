package protocol

// BundledFirmware is one firmware image the host ships beside FES as a
// separate, replaceable core-media object. The host selects it by default for
// a title of CoreID whose package names ROMID at exactly Size bytes; a title
// with its own selection keeps it. MediaID is the image's SHA-256 and its
// core-media identity.
type BundledFirmware struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	CoreID      string `json:"core_id"`
	ROMID       string `json:"rom_id"`
	Size        int64  `json:"size"`
	MediaID     string `json:"media_id"`
	Licence     string `json:"licence"`
	LicenceName string `json:"licence_name"`
	LicenceText string `json:"licence_text,omitempty"`
	Notice      string `json:"notice"`
	OriginURL   string `json:"origin_url"`
	// FitsInstalled says an installed package of CoreID names ROMID at
	// exactly Size bytes, so the host selects this image for its titles.
	// Launchers claim built-in firmware for a core only when it is set.
	FitsInstalled bool `json:"fits_installed,omitempty"`
	// SourceURL and SourceSHA256 name the corresponding source code of a
	// free software image.
	SourceURL    string `json:"source_url,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	// Catalog says the host installed this image from the catalog (ADR
	// 0014) rather than taking it from kit software.
	Catalog bool `json:"catalog,omitempty"`
}

// BundledLocation is a pinned download: an archive an image came from, or
// its corresponding source.
type BundledLocation struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// BundledDisk is a disk the host offers for CoreID. The disk shelf makes
// private copies of Field Notes 64 and FreeDOS. Only the PC/XT also starts
// with its bundled disk when a title has none.
type BundledDisk struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	CoreID      string            `json:"core_id"`
	Size        int64             `json:"size"`
	MediaID     string            `json:"media_id"`
	Licence     string            `json:"licence"`
	LicenceName string            `json:"licence_name"`
	LicenceText string            `json:"licence_text,omitempty"`
	Notice      string            `json:"notice"`
	Origins     []BundledLocation `json:"origins"`
	Sources     []BundledLocation `json:"sources,omitempty"`
	// Catalog says the host installed this disk from the catalog.
	Catalog bool `json:"catalog,omitempty"`
}

// FieldNotes64 identifies the catalog disk and the matching choice when
// creating a personal copy. Other bundled disks are never relabelled as it.
const FieldNotes64 = "field-notes-64"

func (d BundledDisk) IsFieldNotes64() bool {
	return d.ID == FieldNotes64 && d.CoreID == "fes.c64" && d.Size == C64DiskBytes
}

// BundledSoundFont is one General MIDI SoundFont (.sf2) the host ships beside
// FES for CoreID (such as TimGM6mb for fes.pc386). MediaID is the file's
// SHA-256 and its core-media identity.
type BundledSoundFont struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	CoreID      string            `json:"core_id"`
	Size        int64             `json:"size"`
	MediaID     string            `json:"media_id"`
	Licence     string            `json:"licence"`
	LicenceName string            `json:"licence_name"`
	LicenceText string            `json:"licence_text,omitempty"`
	Notice      string            `json:"notice"`
	Origins     []BundledLocation `json:"origins"`
	Sources     []BundledLocation `json:"sources,omitempty"`
	// Catalog says the host installed this SoundFont from the catalog.
	Catalog bool `json:"catalog,omitempty"`
}

// BundledFirmwareList is GET /api/v1/library/firmware/bundled. A host with
// no bundled firmware returns an empty list; an older host has no route, and
// a host older than bundled disks or SoundFonts leaves those fields out.
type BundledFirmwareList struct {
	Firmware   []BundledFirmware  `json:"firmware"`
	Disks      []BundledDisk      `json:"disks,omitempty"`
	SoundFonts []BundledSoundFont `json:"soundfonts,omitempty"`
}
