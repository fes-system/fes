//go:build tamago

// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

// DefaultMaxSynthSampleBytes bounds the parsed SF2 16-bit PCM sample pool on
// DE25 bare-metal TamaGo (256 MiB total RAM). Covers TimGM6mb (~6 MiB),
// Roland SC-55 (~28 MiB), GeneralUser GS (~30 MiB), and WeedsGM3 (~54 MiB).
const DefaultMaxSynthSampleBytes int64 = 64 << 20
