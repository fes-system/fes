package protocol

import "github.com/fes-system/fes/sources/software/protocol/internal/generated"

// Unified native core ABI (fes.core 2.0) contracts (ADR 0016 Phase 2).
const (
	CoreV2ABIID          = generated.FesCoreABIID
	CoreV2MediaTransport = "fes-core-media-unit-v2"
	CoreMediaMinBytes    = uint32(generated.FesCoreMediaMinBytes)
	CoreMediaMaxBytes    = int64(generated.FesCoreMediaMaxBytes)
	CoreMediaChunkBytes  = generated.FesCoreMediaChunkMaxBytes
)

// CoreV2ABI reports whether (id, major, minor) is a supported fes.core 2.x contract.
func CoreV2ABI(id string, major, minor int64) bool {
	return id == CoreV2ABIID && major == int64(generated.FesCoreABIMajor) &&
		minor >= 0 && minor <= int64(generated.FesCoreABIMinor)
}

func activeCoreV2(p *CorePackageStatus) bool {
	return p != nil && CoreV2ABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor))
}

func CoreVideoScanoutInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceVideoScanoutID, Major: generated.FesCoreInterfaceVideoScanoutMajor, Minor: generated.FesCoreInterfaceVideoScanoutMinor}
}

func CoreVideoOverlayInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceVideoOverlayID, Major: generated.FesCoreInterfaceVideoOverlayMajor, Minor: generated.FesCoreInterfaceVideoOverlayMinor}
}

func CoreVideoBlitterInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceVideoBlitterID, Major: generated.FesCoreInterfaceVideoBlitterMajor, Minor: generated.FesCoreInterfaceVideoBlitterMinor}
}

func CoreMemoryHpsDdrInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceMemoryHpsDdrID, Major: generated.FesCoreInterfaceMemoryHpsDdrMajor, Minor: generated.FesCoreInterfaceMemoryHpsDdrMinor}
}

func CoreAudioPcmInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: generated.FesCoreInterfaceAudioPcmS16Stereo48kMajor, Minor: generated.FesCoreInterfaceAudioPcmS16Stereo48kMinor}
}

func CoreAudioHostPcmInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceAudioHostPcmID, Major: generated.FesCoreInterfaceAudioHostPcmMajor, Minor: generated.FesCoreInterfaceAudioHostPcmMinor}
}

func CoreInputGamepadInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceInputGamepadID, Major: generated.FesCoreInterfaceInputGamepadMajor, Minor: generated.FesCoreInterfaceInputGamepadMinor}
}

func CoreInputKeypadInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceInputKeypadID, Major: generated.FesCoreInterfaceInputKeypadMajor, Minor: generated.FesCoreInterfaceInputKeypadMinor}
}

func CoreInputKeyboardInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceInputKeyboardID, Major: generated.FesCoreInterfaceInputKeyboardMajor, Minor: generated.FesCoreInterfaceInputKeyboardMinor}
}

func CoreInputPointerInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceInputPointerID, Major: generated.FesCoreInterfaceInputPointerMajor, Minor: generated.FesCoreInterfaceInputPointerMinor}
}

func StorageRomLoadInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceStorageRomLoadID, Major: generated.FesCoreInterfaceStorageRomLoadMajor, Minor: generated.FesCoreInterfaceStorageRomLoadMinor}
}

// ROMLoadReady checks the reset-held upload at launch. Only the package's
// observed unit 0 can confirm it, with no writable media binding.
func ROMLoadReady(p *CorePackageStatus, size int64) bool {
	u, ok := MediaUnit(p, 0)
	return ok && activeCoreV2(p) && u.Interface == StorageRomLoadInterface() &&
		u.State == MediaUnitReady && u.Persistence == nil && (u.Saveable == nil || !*u.Saveable) &&
		int64(u.MinBytes) <= size && size <= int64(u.MaxBytes)
}

func StorageRemovableInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceStorageRemovableID, Major: generated.FesCoreInterfaceStorageRemovableMajor, Minor: generated.FesCoreInterfaceStorageRemovableMinor}
}

func StorageBlockInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceStorageBlockID, Major: generated.FesCoreInterfaceStorageBlockMajor, Minor: generated.FesCoreInterfaceStorageBlockMinor}
}

func PersistStateInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfacePersistStateID, Major: generated.FesCoreInterfacePersistStateMajor, Minor: generated.FesCoreInterfacePersistStateMinor}
}

func RtcWallClockInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesCoreInterfaceRtcWallClockID, Major: generated.FesCoreInterfaceRtcWallClockMajor, Minor: generated.FesCoreInterfaceRtcWallClockMinor}
}
