#!/usr/bin/env python3
"""Forward DOSBox-X SST-1 writes over a dedicated SSH exec channel."""
import argparse
import collections
import json
import struct
import subprocess
import sys

RECORD = struct.Struct("<III")
COUNT = struct.Struct("<I")
CAPACITY = 2048


def batches(source):
    pending = bytearray()
    while True:
        chunk = source.read1(CAPACITY * RECORD.size - len(pending))
        if not chunk:
            if pending:
                raise ValueError(f"truncated PCI record ({len(pending)} bytes)")
            return
        pending.extend(chunk)
        n = len(pending) // RECORD.size
        if n:
            yield bytes(pending[:n * RECORD.size])
            del pending[:n * RECORD.size]


def inspect(source):
    counts = collections.Counter()
    first = {}
    back = False
    for data in batches(source):
        for addr, value, mask in RECORD.iter_unpack(data):
            i = counts["records"]
            counts["records"] += 1
            def note(key):
                counts[key] += 1
                first.setdefault(key, dict(record=i, address=hex(addr), value=hex(value), mask=hex(mask)))
            if mask != 0xffffffff:
                note("partial")
            if addr & 0xff000003:
                note("invalid")
            elif 0x400000 <= addr < 0x800000:
                note("lfb")
            elif 0x800000 <= addr < 0xa00000:
                note("texture")
            elif 0xa00000 <= addr < 0xe00000:
                note("absent_tmu")
            elif addr < 0x400000 and (not addr & 0x3c00 or addr & 0x400):
                reg = addr & 1023
                if reg == 0x110:
                    back = bool(value & 0x4000)
                elif reg in (0x80, 0x100, 0x124):
                    note("fill" if reg == 0x124 else "triangle")
                    if not back:
                        note("front_draw")
                elif reg == 0x128:
                    note("swap")
                    if not value & 1:
                        note("immediate_swap")
    return dict(counts=counts, first=first)


def transfer(source, command):
    # The transport is a caller-provided argv, e.g. ssh -T host sst1-receive 7.
    # No listening port, address selection, or implicit reconnection.
    sent = 0
    with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as peer:
        try:
            peer.stdin.write(b"FES1")
            for data in batches(source):
                n = len(data) // RECORD.size
                peer.stdin.write(COUNT.pack(n) + data)
                peer.stdin.flush()
                sent += n
            if not sent:
                raise ValueError("empty PCI stream")
            peer.stdin.write(COUNT.pack(0))
            peer.stdin.close()
            receipt = peer.stdout.read(32)
            if peer.wait() or receipt != f"{sent}\n".encode():
                raise ValueError(f"expected a drain receipt for {sent} records")
        except BaseException:
            peer.kill()
            raise
    return sent


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--inspect", action="store_true", help="summarise locally without opening a connection")
    parser.add_argument("transport", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if args.inspect == bool(args.transport):
        parser.error("specify either --inspect or a transport command")
    if args.inspect:
        print(json.dumps(inspect(sys.stdin.buffer), indent=2))
    else:
        sent = transfer(sys.stdin.buffer, args.transport)
        print(f"Drained {sent} SST-1 writes", file=sys.stderr)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        sys.exit(f"sst1: {error}")
