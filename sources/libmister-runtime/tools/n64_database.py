#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Write src/native/mister_n64_database.inc from MiSTer-devel/N64_ROM_Database's N64-database.txt.

    tools/n64_database.py N64-database.txt COMMIT > src/native/mister_n64_database.inc

Each line's key keeps its place in the file, because the first match counts.
"""
import re
import sys

SAVES = {"eeprom512": 1, "eeprom2k": 2, "sram32k": 3, "sram96k": 4, "flash128k": 5}
# The core's CIC setting, and the region each boot chip belongs to.
CICS = {name: at for at, name in enumerate((
    "cic6101", "cic6102", "cic7101", "cic7102", "cic6103", "cic7103", "cic6105", "cic7105", "cic6106", "cic7106",
    "cic8303", "cic8401", "cic5167", "cicddus", "cic5101"))}
REGIONS = {"ntsc": 0, "pal": 1}
FLAGS = {"noepak": 1 << 10, "cpak": 1 << 11, "rpak": 1 << 12, "tpak": 1 << 13, "rtc": 1 << 14}
ENTRY = re.compile(r"(?:([0-9a-fA-F]{32})|ID:([A-Z0-9_]{1,6}))[ \t]+([^#;]*)")
PATCH = re.compile(r"[Pp]([0-9a-fA-F]{1,8}):([0-9a-fA-F]{1,8})(?::([Tt]))?$")


def parse(text):
    md5s, ids, patches = [], [], []
    for number, line in enumerate(text.splitlines(), 1):
        if not line.strip() or line.startswith(";"):
            continue
        entry = ENTRY.match(line)
        if not entry:
            raise SystemExit(f"line {number}: not an entry: {line[:60]}")
        digest, cart, tags = entry.groups()
        save = cic = region = None
        flags = 0
        for tag in re.split(r"[| \t]+", tags.strip().lower()):
            patch = PATCH.match(tag)
            if not tag:
                continue
            if patch:
                if not digest:
                    raise SystemExit(f"line {number}: a patch needs one exact file")
                if not patch[3]:  # ":T" is for the Turbo core only
                    patches.append((len(md5s), int(patch[1], 16), int(patch[2], 16)))
            elif tag in SAVES:
                save = SAVES[tag]
            elif tag in CICS:
                cic = CICS[tag]
                if tag[3] in "67":
                    region = int(tag[3] == "7")
            elif tag in REGIONS:
                region = REGIONS[tag]
            elif tag in FLAGS:
                flags |= FLAGS[tag]
            else:
                raise SystemExit(f"line {number}: unknown tag {tag}")
        if region is None and cic is not None:
            region = 0
        word = flags | (save or 0) | (0 if cic is None else cic + 1) << 4 | (0 if region is None else region + 1) << 8
        if digest:
            md5s.append((digest.lower(), word))
        else:
            ids.append((cart, word))
    return md5s, ids, patches


def main():
    path, commit = sys.argv[1:]
    if not re.fullmatch("[0-9a-f]{40}", commit):
        raise SystemExit("name the database's commit")
    with open(path, encoding="utf-8") as source:
        md5s, ids, patches = parse(source.read())
    print("// SPDX-License-Identifier: GPL-3.0-or-later")
    print(f"// Written by tools/n64_database.py from https://github.com/MiSTer-devel/N64_ROM_Database at\n// {commit}.")
    print("constexpr Md5Entry kMd5Entries[] = {")
    for digest, word in md5s:
        print(f'\t{{"{digest}", {word:#06x}}},')
    print("};\nconstexpr IdEntry kIdEntries[] = {")
    for cart, word in ids:
        print(f'\t{{"{cart}", {word:#06x}}},')
    print("};\n// The kMd5Entries index, the ROM's 32-bit word and the bits to flip in it, byte 0 lowest.")
    print("constexpr Patch kPatches[] = {")
    for entry, address, bits in patches:
        print(f"\t{{{entry}, {address:#x}, {bits:#010x}}},")
    print("};")


if __name__ == "__main__":
    main()
