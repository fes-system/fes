#!/usr/bin/env python3
"""Run the instrumented DOSBox-X with ordered SST-1 status over SSH."""
import argparse
import collections
import contextlib
import json
import os
import socket
import subprocess
import sys
import time

if __package__:
    from .sst1_send import COUNT, RECORD, batches
else:
    from sst1_send import COUNT, RECORD, batches


def relay(source, reply, peer, capture=None):
    counts = collections.Counter()
    start = time.monotonic()
    wait = 0.0
    peer.stdin.write(b"FES2")

    def send(data):
        if not data:
            return
        if capture:
            capture.write(data)
        n = len(data) // RECORD.size
        peer.stdin.write(COUNT.pack(n) + data)
        counts["writes"] += n

    for data in batches(source):
        begin = 0
        for i, (addr, value, mask) in enumerate(RECORD.iter_unpack(data)):
            if addr != 0xffffffff:
                if addr < 0x400000 and addr & 1023 == 0x128 and (not addr & 0x3c00 or addr & 0x400):
                    counts["swaps"] += 1
                continue
            if mask == 1:
                counts["software_register_reads" if value < 0x400000 else "software_memory_reads"] += 1
            elif mask or value:
                raise ValueError("invalid read marker")
            send(data[begin:i * RECORD.size])
            begin = (i + 1) * RECORD.size
            if mask:
                continue
            before = time.monotonic()
            peer.stdin.write(COUNT.pack(0xffffffff))
            peer.stdin.flush()
            word = peer.stdout.read(4)
            if len(word) != 4:
                raise ValueError("lost card status")
            wait += time.monotonic() - before
            status, = COUNT.unpack(word)
            counts["status_reads"] += 1
            counts["busy_reads"] += bool(status & 0x200)
            counts["pending_reads"] += bool(status & 0x70000000)
            reply(word)
        send(data[begin:])
        peer.stdin.flush()
    peer.stdin.write(COUNT.pack(0))
    peer.stdin.close()
    receipt = peer.stdout.read(32)
    if not counts["writes"] or receipt != f"{counts['writes']}\n".encode() or peer.wait():
        raise ValueError("missing or invalid final drain receipt")
    return dict(counts, elapsed_s=time.monotonic()-start, status_wait_s=wait)


def run(guest, transport, swaps=None, capture=None, poll_us=0):
    with contextlib.ExitStack() as stack:
        host, child = map(stack.enter_context, socket.socketpair())
        env = dict(os.environ, FES_SST1_LIVE_FD=str(child.fileno()))
        env.pop("FES_SST1_SWAP_LIMIT", None)
        env.pop("FES_SST1_POLL_US", None)
        if poll_us:
            env["FES_SST1_POLL_US"] = str(poll_us)
        if swaps:
            env["FES_SST1_SWAP_LIMIT"] = str(swaps)
        peer = stack.enter_context(subprocess.Popen(transport, stdin=subprocess.PIPE, stdout=subprocess.PIPE))
        stack.callback(peer.kill)
        game = stack.enter_context(subprocess.Popen(guest, env=env, pass_fds=(child.fileno(),)))
        stack.callback(game.kill)
        child.close()
        with host.makefile("rb") as source:
            result = relay(source, host.sendall, peer, capture)
        if game.wait() or (swaps and result.get("swaps") != swaps):
            raise ValueError("guest failed or ended before requested swap")
        return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--swaps", type=int)
    parser.add_argument("--poll-us", type=int, default=0, help="reuse status between writes for up to 1000 us")
    parser.add_argument("--capture", help="new private raw write file for local comparison")
    parser.add_argument("commands", nargs=argparse.REMAINDER, help="transport argv -- guest argv")
    args = parser.parse_args()
    if "--" not in args.commands or args.swaps is not None and not 0 < args.swaps <= 0xffffffff:
        parser.error("expected transport -- guest and a positive optional swap limit")
    if not 0 <= args.poll_us <= 1000:
        parser.error("--poll-us must be 0..1000")
    i = args.commands.index("--")
    if not i or i+1 == len(args.commands):
        parser.error("both commands required")
    with contextlib.ExitStack() as stack:
        capture = None
        if args.capture:
            capture = stack.enter_context(os.fdopen(os.open(args.capture, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb"))
        print(json.dumps(run(args.commands[i+1:], args.commands[:i], args.swaps, capture, args.poll_us)))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        sys.exit(f"sst1: {error}")
