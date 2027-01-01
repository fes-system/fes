#!/usr/bin/env python3
"""Pack a private normal-core checkpoint and just the pre-CPU SST-1 setup for FES4."""
import argparse
from pathlib import Path
import struct
import sys

RAM = 32 << 20
HEADER = struct.Struct("<32I")
CHECKPOINT = struct.Struct("<14I")
RECORD = struct.Struct("<III")
MAX_SETUP = (RAM - HEADER.size) // 8


def fbi(addr):
    return addr < 0x400000 and (not (addr & 0x3c00) or bool(addr & 0x400))


def setup(source, swap):
    # Keep register and TMU state. Recreate both colour surfaces by
    # executing the last two complete frames before the checkpoint.
    if swap < 2:
        raise ValueError("two setup swaps required")
    # The prefix before the two setup draws has no geometry left to
    # consume a vertex or gradient. Keep the final value at each address
    # and its position among the texture, palette and configuration writes.
    # FBIINIT3 can change the slot selected by the same upper-aperture
    # address, so distinguish both layouts. The two draws stay intact.
    records = bytearray()
    last = {}
    grouped = 0
    count = 0
    while count < swap:
        block = source.read(RECORD.size * 16384)
        if not block:
            raise ValueError("missing checkpoint swap")
        for pos in range(0, len(block)-RECORD.size+1, RECORD.size):
            addr, data, mask = RECORD.unpack_from(block, pos)
            reg = addr & 1023
            is_fbi = fbi(addr)
            prefix = count < swap-2
            drawing = is_fbi and reg in (0x80, 0x100, 0x124, 0x128)
            if not (prefix and (drawing or 0x400000 <= addr < 0x800000)):
                if addr >= 1 << 24 or addr & 3 or mask != 0xffffffff:
                    raise ValueError("non-dword setup write")
                if is_fbi and reg == 0x21c:
                    grouped = data & 1
                word = block[pos:pos+RECORD.size]
                if prefix and addr < 0x400000 and (8 <= reg < 0x80 or 0x88 <= reg < 0x100):
                    # Reinsert to preserve the order of the surviving
                    # writes even when two addresses alias one slot.
                    key = (addr, grouped)
                    last.pop(key, None)
                    last[key] = (len(records), word)
                else:
                    records.extend(word)
                if len(records) + len(last) * RECORD.size > MAX_SETUP * RECORD.size:
                    raise ValueError("setup overlaps checkpoint")
            if is_fbi and reg == 0x128:
                count += 1
                if count == swap:
                    break
        if count < swap and len(block) % RECORD.size:
            raise ValueError("short setup record")
    if not last:
        return records
    result = bytearray()
    start = 0
    for end, word in last.values():
        result.extend(records[start:end])
        result.extend(word)
        start = end
    result.extend(records[start:])
    return result


def pack(bar, state, text, timer, frames, throughput, *, phase=0):
    if phase not in (0, 1) or (phase and not throughput):
        raise ValueError("phase must be zero or one elapsed tick in throughput mode only")
    raw = state.read(CHECKPOINT.size)
    if len(raw) != CHECKPOINT.size:
        raise ValueError("short checkpoint")
    magic, pc, flags, selector, *values = CHECKPOINT.unpack(raw)
    registers, fpu, swap = values[:8], values[8], values[9]
    lo, hi = text
    if magic != 0x31504358 or not 0 <= lo <= pc < hi <= RAM-32 or selector > 65535:
        raise ValueError("expected a flat IA-32 checkpoint with executable EIP")
    if flags & 0xfffff528 or not flags & 2 or fpu & 63 != 63 or fpu & 0x300 == 0x100:
        raise ValueError("unsupported flags or x87 control")
    if not 0 <= timer <= RAM-4 or timer & 3 or (timer < hi and timer+4 > lo):
        raise ValueError("timer must be aligned, in RAM and outside executable memory")
    if not 1 <= frames <= 4094:
        raise ValueError("expected 1 to 4094 application frames")
    memory = state.read(RAM+1)
    if len(memory) != RAM:
        raise ValueError("expected exactly 32 MiB of RAM")
    ticks, = struct.unpack_from("<I", memory, timer)
    # The CPU adds two ticks on entry. If the checkpoint was taken
    # halfway through this period, only one tick remains. Preserve all
    # captured RAM, including the original word, even across wrap.
    ticks = (ticks - phase) & 0xffffffff
    words = (0x32335846, pc, flags, selector, *registers, fpu, lo, hi, timer, ticks, frames, int(throughput))
    header = HEADER.pack(*words, *([0]*(32-len(words))))
    return setup(bar, swap), header, memory


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bar", type=Path, help="matching FD3 file")
    parser.add_argument("checkpoint", type=Path, help="FD4 checkpoint")
    parser.add_argument("output", type=Path, help="new, private file for sst1-receive")
    parser.add_argument("--text", type=lambda x: int(x, 0), nargs=2, required=True, metavar=("LO", "HI"),
                        help="read-only executable range, exclusive end")
    parser.add_argument("--timer", type=lambda x: int(x, 0), required=True, help="guest 60 Hz timer word")
    parser.add_argument("--frames", type=int, required=True)
    parser.add_argument("--throughput", action="store_true",
                        help="advance two guest ticks per swap instead of using a real-time clock")
    parser.add_argument("--throughput-phase", type=int, choices=(0, 1),
                        help="ticks already elapsed in the first two-tick period (default 0, requires --throughput)")
    args = parser.parse_args()
    if args.throughput_phase is not None and not args.throughput:
        parser.error("--throughput-phase requires --throughput")
    with args.bar.open("rb") as bar, args.checkpoint.open("rb") as state:
        records, header, memory = pack(bar, state, args.text, args.timer, args.frames, args.throughput,
                                       phase=args.throughput_phase or 0)
    count = len(records)//RECORD.size
    with args.output.open("xb") as out:
        args.output.chmod(0o600)
        out.write(struct.pack("<4sI", b"FES4", count))
        out.write(records)
        out.write(header)
        out.write(memory)
    timer = ("throughput timer, two ticks per guest swap (double game speed at 60 draws/s)"
             if args.throughput else "real-time timer, 60 ticks per second")
    if args.throughput_phase:
        timer += ", one tick already elapsed at entry"
    print(f"{count} setup writes, two setup swaps, {args.frames} guest swaps, {timer}", file=sys.stderr)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as err:
        sys.exit(f"SST-1 application packing failed: {err}")
