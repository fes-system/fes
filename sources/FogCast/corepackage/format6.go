package corepackage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	MaxMediaSlots           = 8
	MaxMediaSlotBytes       = 943_718_400 // matches PceCDMaxBytes
	MaxMediaSlotExtensions  = 32
	MaxFirmwareSlots        = 8
	MaxFirmwareFiles        = 8
	MaxFirmwareExtensions   = 16
	MaxFirmwareCandidates   = 8
	MaxFirmwareSizes        = 8
	MaxFirmwareFileBytes    = 16 << 20
	MaxFirmwareCandidateLen = 128
)

var mediaExtensionRE = regexp.MustCompile(`^\.[a-z0-9]{1,15}$`)

var (
	mediaSlotKeys     = []string{"id", "kind", "transport", "target_index", "required", "hot_swap", "writable", "min_bytes", "max_bytes"}
	mediaSlotOptKeys  = []string{"extensions", "format", "icon"}
	firmwareSlotKeys  = []string{"id", "required", "delivery", "files"}
	firmwareSlotOpt   = []string{"when_extensions", "region_keyed"}
	firmwareFileKeys  = []string{"role", "target_index", "sizes"}
	firmwareFileOpt   = []string{"candidates"}
	validMediaKinds   = map[string]bool{"cartridge": true, "disk": true, "floppy": true, "hard_disk": true, "disc": true, "cassette": true, "romset": true}
	validMediaTrans   = map[string]bool{"rom-load": true, "removable": true, "block": true, "mister-ioctl": true, "mister-sd": true}
	validFWDeliveries = map[string]bool{"rom-link": true, "rom-load": true, "mister-ioctl": true, "mister-neogeo-pack": true, "mister-snes-chip": true, "mister-snes-chip-optional": true}
)

// MediaDeclaration declares a format-6 core's media slots (ADR 0016).
type MediaDeclaration struct {
	Slots []MediaSlotDescriptor `toml:"slots" json:"slots"`
}

// MediaSlotDescriptor describes one media slot declared in a format-6 manifest.
type MediaSlotDescriptor struct {
	ID          string   `toml:"id" json:"id"`
	Kind        string   `toml:"kind" json:"kind"`
	Transport   string   `toml:"transport" json:"transport"`
	TargetIndex int64    `toml:"target_index" json:"target_index"`
	Required    bool     `toml:"required" json:"required"`
	HotSwap     bool     `toml:"hot_swap" json:"hot_swap"`
	Writable    bool     `toml:"writable" json:"writable"`
	Extensions  []string `toml:"extensions,omitempty" json:"extensions,omitempty"`
	MinBytes    int64    `toml:"min_bytes" json:"min_bytes"`
	MaxBytes    int64    `toml:"max_bytes" json:"max_bytes"`
	Format      string   `toml:"format,omitempty" json:"format,omitempty"`
	Icon        string   `toml:"icon,omitempty" json:"icon,omitempty"`
}

// FirmwareDeclaration declares a format-6 core's user-supplied firmware slots (ADR 0016).
type FirmwareDeclaration struct {
	Slots []FirmwareSlotDescriptor `toml:"slots" json:"slots"`
}

// FirmwareSlotDescriptor describes one firmware slot (single file or multi-file folder).
type FirmwareSlotDescriptor struct {
	ID             string                   `toml:"id" json:"id"`
	Required       bool                     `toml:"required" json:"required"`
	Delivery       string                   `toml:"delivery" json:"delivery"`
	WhenExtensions []string                 `toml:"when_extensions,omitempty" json:"when_extensions,omitempty"`
	RegionKeyed    bool                     `toml:"region_keyed,omitempty" json:"region_keyed,omitempty"`
	Files          []FirmwareFileDescriptor `toml:"files" json:"files"`
}

// FirmwareFileDescriptor describes one firmware file inside a firmware slot.
type FirmwareFileDescriptor struct {
	Role        string   `toml:"role" json:"role"`
	TargetIndex int64    `toml:"target_index" json:"target_index"`
	Candidates  []string `toml:"candidates,omitempty" json:"candidates,omitempty"`
	Sizes       []int64  `toml:"sizes" json:"sizes"`
}

func validateFormat6Declarations(d Descriptor) error {
	if d.Format != 6 {
		if d.Media != nil || d.Firmware != nil || d.CPU != nil {
			return errors.New("core package: media, firmware, and cpu declarations require format 6")
		}
		return nil
	}
	if d.Media != nil {
		if err := validateMediaDeclaration(*d.Media); err != nil {
			return err
		}
	}
	if d.Firmware != nil {
		if err := validateFirmwareDeclaration(*d.Firmware); err != nil {
			return err
		}
	}
	if err := validateCPUDeclaration(d); err != nil {
		return err
	}
	if d.ABI.ID == "fes.core" && d.ABI.Major == 2 {
		if err := validateCoreV2SlotCollisions(d); err != nil {
			return err
		}
	}
	return nil
}

func validateCoreV2SlotCollisions(d Descriptor) error {
	mediaUnits := make(map[int64]struct{})
	if d.Media != nil {
		for _, s := range d.Media.Slots {
			if _, dup := mediaUnits[s.TargetIndex]; dup {
				return fmt.Errorf("core package: duplicate fes.core media slot target_index %d", s.TargetIndex)
			}
			mediaUnits[s.TargetIndex] = struct{}{}
		}
	}
	if d.Firmware != nil {
		fwRomLoad := make(map[int64]struct{})
		for _, s := range d.Firmware.Slots {
			if s.Delivery != "rom-load" {
				continue
			}
			for _, f := range s.Files {
				if _, hit := mediaUnits[f.TargetIndex]; hit {
					return fmt.Errorf("core package: firmware rom-load target_index %d collides with media slot", f.TargetIndex)
				}
				if _, dup := fwRomLoad[f.TargetIndex]; dup {
					return fmt.Errorf("core package: duplicate firmware rom-load target_index %d", f.TargetIndex)
				}
				fwRomLoad[f.TargetIndex] = struct{}{}
			}
		}
	}
	return nil
}

func validateMediaDeclaration(m MediaDeclaration) error {
	if len(m.Slots) < 1 || len(m.Slots) > MaxMediaSlots {
		return fmt.Errorf("core package: media.slots must contain 1 through %d slots", MaxMediaSlots)
	}
	seen := make(map[string]struct{}, len(m.Slots))
	for i, s := range m.Slots {
		field := fmt.Sprintf("media.slots[%d]", i)
		if err := identifier(s.ID, field+".id"); err != nil {
			return err
		}
		if _, dup := seen[s.ID]; dup {
			return fmt.Errorf("core package: duplicate media slot id %s", s.ID)
		}
		seen[s.ID] = struct{}{}
		if !validMediaKinds[s.Kind] {
			return fmt.Errorf("core package: invalid %s.kind", field)
		}
		if !validMediaTrans[s.Transport] {
			return fmt.Errorf("core package: invalid %s.transport", field)
		}
		if s.TargetIndex < 0 || s.TargetIndex > 255 {
			return fmt.Errorf("core package: %s.target_index must be 0 through 255", field)
		}
		if s.MinBytes < 1 || s.MinBytes > MaxMediaSlotBytes || s.MaxBytes < s.MinBytes || s.MaxBytes > MaxMediaSlotBytes {
			return fmt.Errorf("core package: %s byte bounds are invalid", field)
		}
		if len(s.Extensions) > MaxMediaSlotExtensions {
			return fmt.Errorf("core package: %s.extensions exceeds %d entries", field, MaxMediaSlotExtensions)
		}
		if err := validateUniqueExtensions(s.Extensions, field+".extensions"); err != nil {
			return err
		}
		if s.Format != "" {
			if err := identifier(s.Format, field+".format"); err != nil {
				return err
			}
		}
		if s.Icon != "" {
			if err := identifier(s.Icon, field+".icon"); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateFirmwareDeclaration(f FirmwareDeclaration) error {
	if len(f.Slots) < 1 || len(f.Slots) > MaxFirmwareSlots {
		return fmt.Errorf("core package: firmware.slots must contain 1 through %d slots", MaxFirmwareSlots)
	}
	seenSlots := make(map[string]struct{}, len(f.Slots))
	for i, s := range f.Slots {
		field := fmt.Sprintf("firmware.slots[%d]", i)
		if err := identifier(s.ID, field+".id"); err != nil {
			return err
		}
		if _, dup := seenSlots[s.ID]; dup {
			return fmt.Errorf("core package: duplicate firmware slot id %s", s.ID)
		}
		seenSlots[s.ID] = struct{}{}
		if !validFWDeliveries[s.Delivery] {
			return fmt.Errorf("core package: invalid %s.delivery", field)
		}
		if len(s.WhenExtensions) > MaxFirmwareExtensions {
			return fmt.Errorf("core package: %s.when_extensions exceeds %d entries", field, MaxFirmwareExtensions)
		}
		if err := validateUniqueExtensions(s.WhenExtensions, field+".when_extensions"); err != nil {
			return err
		}
		if len(s.Files) < 1 || len(s.Files) > MaxFirmwareFiles {
			return fmt.Errorf("core package: %s.files must contain 1 through %d entries", field, MaxFirmwareFiles)
		}
		multiFile := len(s.Files) > 1
		seenRoles := make(map[string]struct{}, len(s.Files))
		for j, file := range s.Files {
			ff := fmt.Sprintf("%s.files[%d]", field, j)
			if err := identifier(file.Role, ff+".role"); err != nil {
				return err
			}
			if _, dup := seenRoles[file.Role]; dup {
				return fmt.Errorf("core package: duplicate firmware file role %s in slot %s", file.Role, s.ID)
			}
			seenRoles[file.Role] = struct{}{}
			if file.TargetIndex < 0 || file.TargetIndex > 255 {
				return fmt.Errorf("core package: %s.target_index must be 0 through 255", ff)
			}
			if multiFile && len(file.Candidates) == 0 {
				return fmt.Errorf("core package: %s.candidates is required for multi-file firmware slot %s", ff, s.ID)
			}
			if len(file.Candidates) > MaxFirmwareCandidates {
				return fmt.Errorf("core package: %s.candidates exceeds %d entries", ff, MaxFirmwareCandidates)
			}
			seenCand := make(map[string]struct{}, len(file.Candidates))
			for _, cand := range file.Candidates {
				if !validFirmwareCandidate(cand) {
					return fmt.Errorf("core package: invalid %s.candidates entry", ff)
				}
				if _, dup := seenCand[cand]; dup {
					return fmt.Errorf("core package: duplicate %s.candidates entry %s", ff, cand)
				}
				seenCand[cand] = struct{}{}
			}
			if len(file.Sizes) < 1 || len(file.Sizes) > MaxFirmwareSizes {
				return fmt.Errorf("core package: %s.sizes must contain 1 through %d entries", ff, MaxFirmwareSizes)
			}
			seenSize := make(map[int64]struct{}, len(file.Sizes))
			for _, sz := range file.Sizes {
				if sz < 1 || sz > MaxFirmwareFileBytes {
					return fmt.Errorf("core package: %s.sizes entry out of bounds", ff)
				}
				if _, dup := seenSize[sz]; dup {
					return fmt.Errorf("core package: duplicate %s.sizes entry %d", ff, sz)
				}
				seenSize[sz] = struct{}{}
			}
		}
	}
	return nil
}

func validateUniqueExtensions(exts []string, field string) error {
	seen := make(map[string]struct{}, len(exts))
	for _, ext := range exts {
		if !mediaExtensionRE.MatchString(ext) {
			return fmt.Errorf("core package: invalid %s entry %q", field, ext)
		}
		if _, dup := seen[ext]; dup {
			return fmt.Errorf("core package: duplicate %s entry %q", field, ext)
		}
		seen[ext] = struct{}{}
	}
	return nil
}

func validFirmwareCandidate(name string) bool {
	if len(name) < 1 || len(name) > MaxFirmwareCandidateLen {
		return false
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '/' || c == '\\' || c < 32 || c == 127 {
			return false
		}
	}
	for _, r := range name {
		if r < 32 || (r >= 127 && r <= 159) {
			return false
		}
	}
	return true
}

func validateFormat6Shape(root map[string]any) error {
	if mediaRaw, ok := root["media"]; ok {
		mediaTable, ok := mediaRaw.(map[string]any)
		if !ok {
			return errors.New("core package: media must be a TOML table")
		}
		if err := exactKeys(mediaTable, []string{"slots"}, nil, "media"); err != nil {
			return err
		}
		slots, ok := mediaTable["slots"].([]any)
		if !ok {
			return errors.New("core package: media.slots must be an array of tables")
		}
		for i, raw := range slots {
			table, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("core package: media.slots[%d] must be a TOML table", i)
			}
			if err := exactKeys(table, mediaSlotKeys, mediaSlotOptKeys, fmt.Sprintf("media.slots[%d]", i)); err != nil {
				return err
			}
		}
	}
	if fwRaw, ok := root["firmware"]; ok {
		fwTable, ok := fwRaw.(map[string]any)
		if !ok {
			return errors.New("core package: firmware must be a TOML table")
		}
		if err := exactKeys(fwTable, []string{"slots"}, nil, "firmware"); err != nil {
			return err
		}
		slots, ok := fwTable["slots"].([]any)
		if !ok {
			return errors.New("core package: firmware.slots must be an array of tables")
		}
		for i, raw := range slots {
			table, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("core package: firmware.slots[%d] must be a TOML table", i)
			}
			field := fmt.Sprintf("firmware.slots[%d]", i)
			if err := exactKeys(table, firmwareSlotKeys, firmwareSlotOpt, field); err != nil {
				return err
			}
			files, ok := table["files"].([]any)
			if !ok {
				return fmt.Errorf("core package: %s.files must be an array of tables", field)
			}
			for j, fraw := range files {
				ftable, ok := fraw.(map[string]any)
				if !ok {
					return fmt.Errorf("core package: %s.files[%d] must be a TOML table", field, j)
				}
				if err := exactKeys(ftable, firmwareFileKeys, firmwareFileOpt, fmt.Sprintf("%s.files[%d]", field, j)); err != nil {
					return err
				}
			}
		}
	}
	if cpuRaw, ok := root["cpu"]; ok {
		if err := validateCPUShape(cpuRaw); err != nil {
			return err
		}
	}
	return nil
}

func cloneMediaDeclaration(m *MediaDeclaration) *MediaDeclaration {
	if m == nil {
		return nil
	}
	out := &MediaDeclaration{Slots: make([]MediaSlotDescriptor, len(m.Slots))}
	for i, s := range m.Slots {
		if s.Extensions != nil {
			s.Extensions = append([]string(nil), s.Extensions...)
		}
		out.Slots[i] = s
	}
	return out
}

func cloneFirmwareDeclaration(f *FirmwareDeclaration) *FirmwareDeclaration {
	if f == nil {
		return nil
	}
	out := &FirmwareDeclaration{Slots: make([]FirmwareSlotDescriptor, len(f.Slots))}
	for i, s := range f.Slots {
		if s.WhenExtensions != nil {
			s.WhenExtensions = append([]string(nil), s.WhenExtensions...)
		}
		if s.Files != nil {
			files := make([]FirmwareFileDescriptor, len(s.Files))
			for j, file := range s.Files {
				if file.Candidates != nil {
					file.Candidates = append([]string(nil), file.Candidates...)
				}
				if file.Sizes != nil {
					file.Sizes = append([]int64(nil), file.Sizes...)
				}
				files[j] = file
			}
			s.Files = files
		}
		out.Slots[i] = s
	}
	return out
}

func writeTOMLStringArrayKV(b *strings.Builder, key string, vals []string) {
	b.WriteString(key)
	b.WriteString(" = [")
	for i, v := range vals {
		if i > 0 {
			b.WriteString(", ")
		}
		writeTOMLString(b, v)
	}
	b.WriteString("]\n")
}

func writeTOMLIntArrayKV(b *strings.Builder, key string, vals []int64) {
	b.WriteString(key)
	b.WriteString(" = [")
	for i, v := range vals {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(fmt.Sprintf("%d", v))
	}
	b.WriteString("]\n")
}

func writeTOMLBoolKV(b *strings.Builder, key string, val bool) {
	b.WriteString(key)
	b.WriteString(" = ")
	if val {
		b.WriteString("true\n")
	} else {
		b.WriteString("false\n")
	}
}
