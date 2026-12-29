# mpu401

Pure-Go PC386 MPU-401 General MIDI shared-memory service and SoundFont 2 (`.sf2`) synthesizer for DE25 bare-metal FesOS (`GOOS=tamago GOARCH=arm64` and host Go tests).

- Wire contract: `fes.fabric.pc386-mpu401` (`platform/embedded/fesos/computer/generated/fes_pc386_mpu401.go`), matching Linux `sources/libmister-runtime/src/native/mpu401*.{hpp,cpp}`.
- HPS DDR window: offset `0x02500000`, size `0x80000` (512 KiB).
- Synthesizer: 48 kHz interleaved stereo `int16`, 32 voices with voice stealing and exclusive-class choke, `-3.0 dB` master gain, channel 10 drum bank `128`, ADSR volume envelope, 2-pole low-pass filter, linear interpolation, GM/GS/XG SysEx resets.
- Zero CGO and zero heap allocations in the 1 ms render/poll loop.
