"""The ZX81's reviewed audio sources on the stock DE25 audio PLL.

scanout/audio_reference.py reads this file and refuses a build whose record or
compiled project holds any other bytes. Changing a digest here is a review
decision: add what changed and why to the history below.
"""
# Frozen reviewed implementation. A serializer, wrapper, integration or clock
# change requires another review; source hashes cannot silently follow HEAD.
# The reviewed full-reset export adds only an unused standard-base output and
# its system-reset conduit metadata; audio logic and wiring remain identical.
# The explicit PR recipe adds an opt-in expansion selection to the builder;
# the default internal16K audio sources, wiring and timing source are unchanged.
# PR mode remains ineligible, including when it uses that same builder.
# The OpenROM-only builder refresh preserves all seven audio RTL/SDC sources,
# six integration function ASTs and the actual compiled top byte-for-byte.
# Its source/fitted records are retained under
# /data/fes-de25-main-integration-20261105/audio-openrom-review/.
# The scanout service-window review changes only the wrapper/Tcl master burst
# width and the builder's matching transport checks. Audio RTL, clocks, reset,
# PCM and expansion wiring are unchanged; each new fit still needs its own
# fitted clock/path review.
# The dated policy and fitted records are in docs/validation/
# 2026-11-04-de25-standard-zx81/audio-clock-{reference-proposal.md,fitted-review.json}.
# Current canonical per-fit records are retained under /data/
# fes-de25-main-integration-20261105/main-revalidation-23c-20261111/zx81-qualified/.
# The focused scanout1.3 hotplug source review changes only video-ready
# qualification/conduit checks in the wrapper/Tcl/builder. The audio cone,
# PCM, reset/hold and expansion wiring are unchanged. This source binding
# grants no fitted evidence: all numerical and independent-fit gates remain.
# The board-local source move and exact Quartus lock preserve all seven audio
# payloads and the six integration functions after source-path relocation; see
# docs/validation/2026-11-11-de25-review-repairs/audio-reference-source.json.
# The ZX81-family model review (2026-11-29, approved by Deano) adds only the
# per-model zx81_model.vh define to the QSF and the model's open ROM to the
# MIF. All seven audio RTL/SDC payloads and the compiled top's audio wiring are
# unchanged; of the six integration functions only prepare_standard_board and
# verify_standard_board change, for that define. The exception extends to the
# ZX80, TS1000 and TS1500 packages. Each model's fit still needs its own fitted
# clock/path review; see
# docs/validation/2026-11-29-de25-zx81-family-models/audio-reference-source.json.
# The 2026-11-30 source refresh also records the tape upload cap follow-up:
# ZX80 uses 16383 bytes, ZX81/Timex use 16375, and the required generated
# macro is guarded against an undefined value. A later include-path correction uses `include "fes_computer.vh" so Qsys
# can resolve the header beside the RTL. This does not change audio,
# clocks or compiled audio wiring; the dated record binds these exact RTL
# hashes and the test cross-checks it against SOURCES and the source bytes.
# The per-model RAM review (2026-12-03, approved by Deano) lets each model use
# its stock internal RAM, as fitted.STANDARD_RAM_KIB lists: 1 KiB ZX81 and ZX80,
# 2 KiB TS1000, 16 KiB TS1500. Before, every model used the 16 KiB base. Only
# the machine's builtin RAM block changes; the audio RTL/SDC payloads, clocks,
# PCM and compiled audio wiring are unchanged, and each fit still needs its own
# fitted clock/path review.
# The one-core review (2026-12-25, approved by Deano) replaces the four per-model
# packages with fes.zx81, whose model and memory size are run-time settings.
# It fits 16 KiB of internal RAM (fitted.STANDARD_RAM_KIB), drops the model
# define from the QSF and connects the mailbox's settings words. The audio
# RTL/SDC payloads, clocks, PCM and compiled audio wiring are unchanged; see
# docs/validation/2026-12-25-de25-zx81-one-core/audio-reference-source.json.
# Option 2 (minimal scanout + CPU-HDMI FVI1 capture) ZX81-family profile: same
# audio serializer, stock audio PLL, and constant-0 PCM without the legacy
# expansion socket or dual-720p scanout.
SOURCES = {
    'boards/de25nano/zx81/hps/fes_de25_audio.v': '9f2d1436b75ef1fe489a55ea4139b2f5dcd922072528b6f68d344d851cca6f33',
    'cores/fes-common/rtl/fes_audio_output.v': 'e686a035484907d1690d7e0cd8e91d6ace86146b38bf4d85d4f500690ddfb0dd',
    'cores/fes-common/rtl/fes_audio_i2s.v': '14c24da8c166a623c41bc0ae57fc26c345ed6c419f825f2ba1f4f5057c4435f4',
    'boards/de25nano/zx81/rtl/fes_zx81_min_core.v': 'eaa5daf1fe862a2726191934d71a1eec99df141c737119e674c11fee0ae3b3b1',
    'boards/de25nano/zx81/hps/fes_de25_zx81_min_standard.v': '589b3f93821bc439717065238919762cbf28af5bedb137ec795e8fbdde588d7d',
    'boards/de25nano/zx81/hps/fes_de25_zx81_min_standard_hw.tcl': '61f17f12daeb9f01f77d59476a0badd7a1bccabb542a75f7b91c99b2d59fcdc3',
    'boards/de25nano/zx81/hps/standard-min-clocks.sdc': '7b6f64db6de79aabf8f7801077f45707458d945c1fcf4547caaec02500c54c41',
    'boards/de25nano/zx81/hps/min_build.py': 'bdc2c748f4110dc020ad98825c126f579eb738da8b535472babfa7b0a881dc19',
}
STAGED_NAMES = {
    'boards/de25nano/zx81/hps/standard-min-clocks.sdc': 'standard-clocks.sdc',
}
