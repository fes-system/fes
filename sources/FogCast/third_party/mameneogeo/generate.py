#!/usr/bin/env python3
# SPDX-License-Identifier: BSD-3-Clause
"""Generate sets_gen.go, the Neo Geo cartridge set table, from MAME's neogeo.cpp.

usage: generate.py PATH/TO/src/mame/neogeo/neogeo.cpp > sets_gen.go

The table holds, for every GAME() in the driver whose ROM_START loads a
cartridge (cslot1:*) region: its parent, year, manufacturer and description,
the cartridge device its machine config fixes in the slot (cartslot_fixed),
and the ROM loads of each cartridge region in source order. BIOS regions
(mainbios, audiobios, fixedbios, zoomy, mcu) and NO_DUMP loads are left out.
Load kinds keep MAME's ROMX_LOAD meaning (group size, skip, reverse), and
ROM_CONTINUE, ROM_IGNORE and ROM_RELOAD become pieces of the same file.

Run it on the neogeo.cpp named in upstream.json; the output is deterministic.
"""
import re
import sys

NUM = r'(0x[0-9a-fA-F]+|\d+)'

# Cartridge regions, by MAME tag, and the Go constant the table uses.
REGIONS = {
    'cslot1:maincpu': 'Maincpu',
    'cslot1:fixed': 'Fixed',
    'cslot1:audiocpu': 'Audiocpu',
    'cslot1:audiocrypt': 'Audiocrypt',
    'cslot1:ymsnd:adpcma': 'AdpcmA',
    'cslot1:ymsnd:adpcmb': 'AdpcmB',
    'cslot1:sprites': 'Sprites',
}
# Regions a ROM_START may declare that are not part of the cartridge image.
IGNORED = {'mainbios', 'audiobios', 'fixedbios', 'spritegen:zoomy', 'mcu', 'cslot1:hd64180', 'cslot1:pld'}

# MAME load macros: (group size, skip, reverse).
LOADS = {
    'ROM_LOAD': (1, 0, False),
    'ROM_LOAD16_BYTE': (1, 1, False),
    'ROM_LOAD16_WORD_SWAP': (2, 0, True),
    'ROM_LOAD32_BYTE': (1, 3, False),
    'ROM_LOAD32_WORD_SWAP': (2, 2, True),
}

# The driver's own macros (neogeo.cpp), expanded to the cartridge part they load.
MACROS = {
    'NEO_BIOS_AUDIO_64K': 'ROM_REGION( 0x20000, "cslot1:audiocpu", 0 )\nROM_LOAD( {n}, 0x00000, 0x10000, {h} )\nROM_RELOAD( 0x10000, 0x10000 )',
    'NEO_BIOS_AUDIO_128K': 'ROM_REGION( 0x30000, "cslot1:audiocpu", 0 )\nROM_LOAD( {n}, 0x00000, 0x20000, {h} )\nROM_RELOAD( 0x10000, 0x20000 )',
    'NEO_BIOS_AUDIO_256K': 'ROM_REGION( 0x50000, "cslot1:audiocpu", 0 )\nROM_LOAD( {n}, 0x00000, 0x40000, {h} )\nROM_RELOAD( 0x10000, 0x40000 )',
    'NEO_BIOS_AUDIO_512K': 'ROM_REGION( 0x90000, "cslot1:audiocpu", 0 )\nROM_LOAD( {n}, 0x00000, 0x80000, {h} )\nROM_RELOAD( 0x10000, 0x80000 )',
    'NEO_BIOS_AUDIO_ENCRYPTED_128K': 'ROM_REGION( 0x90000, "cslot1:audiocpu", ROMREGION_ERASEFF )\nROM_REGION( 0x80000, "cslot1:audiocrypt", 0 )\nROM_LOAD( {n}, 0x00000, 0x20000, {h} )',
    'NEO_BIOS_AUDIO_ENCRYPTED_256K': 'ROM_REGION( 0x90000, "cslot1:audiocpu", ROMREGION_ERASEFF )\nROM_REGION( 0x80000, "cslot1:audiocrypt", 0 )\nROM_LOAD( {n}, 0x00000, 0x40000, {h} )',
    'NEO_BIOS_AUDIO_ENCRYPTED_512K': 'ROM_REGION( 0x90000, "cslot1:audiocpu", ROMREGION_ERASEFF )\nROM_REGION( 0x80000, "cslot1:audiocrypt", 0 )\nROM_LOAD( {n}, 0x00000, 0x80000, {h} )',
    'NEO_SFIX_64K': 'ROM_REGION( 0x20000, "cslot1:fixed", 0 )\nROM_LOAD( {n}, 0x000000, 0x10000, {h} )',
    'NEO_SFIX_128K': 'ROM_REGION( 0x20000, "cslot1:fixed", 0 )\nROM_LOAD( {n}, 0x000000, 0x20000, {h} )',
}
BIOS_LINES = ('NEOGEO_BIOS', 'ROM_Y_ZOOM', 'ROM_SYSTEM_BIOS', 'ROM_LOAD16_WORD_SWAP_BIOS', 'ROM_DEFAULT_BIOS',
              'NEOGEO_UNIBIOS_')


def fail(msg):
    sys.exit('generate.py: ' + msg)


def strip_comments(text):
    text = re.sub(r'/\*.*?\*/', ' ', text, flags=re.S)
    return re.sub(r'//[^\n]*', '', text)


def games(src):
    out = []
    pat = re.compile(r'^GAME\(\s*([^,]+?),\s*(\w+),\s*(\w+),\s*(\w+),\s*\w+,\s*\w+,\s*\w+,\s*\w+,\s*'
                     r'"((?:[^"\\]|\\.)*)",\s*"((?:[^"\\]|\\.)*)"', re.M)
    for m in pat.finditer(src):
        year, name, parent, machine, maker, title = m.groups()
        out.append(dict(name=name, parent='' if parent == '0' or parent == 'neogeo' else parent,
                        machine=machine, year=year, maker=maker, title=title))
    return out


def carts(src):
    """Machine config name -> cartridge slot option, following calls to other configs."""
    bodies = {m.group(1): m.group(2) for m in
              re.finditer(r'^void \w+::(\w+)\(machine_config &config\)\s*\{(.*?)^\}', src, re.M | re.S)}

    def resolve(name, seen=()):
        body = bodies.get(name)
        if body is None or name in seen:
            return None
        c = re.search(r'cartslot_fixed\(config, "([^"]+)"\)', body)
        if c:
            return c.group(1)
        for call in re.findall(r'^\s*(\w+)\(config\);', body, re.M):
            r = resolve(call, seen + (name,))
            if r:
                return r
        return None
    return resolve


def expand(block):
    lines = []
    for raw in block.splitlines():
        line = raw.strip()
        if not line:
            continue
        m = re.match(r'(\w+)\(\s*("[^"]+")\s*,\s*(.*)\)\s*$', line)
        if m and m.group(1) in MACROS:
            lines += MACROS[m.group(1)].format(n=m.group(2), h=m.group(3)).splitlines()
            continue
        lines.append(line)
    return lines


def roms(src, name):
    m = re.search(r'ROM_START\(\s*%s\s*\)(.*?)ROM_END' % re.escape(name), src, re.S)
    if not m:
        return None
    regions, files, order = {}, [], []
    cur = None
    last = None  # [file index, group, skip, reverse, file position]

    def file_index(fname, crc, end):
        for i, f in enumerate(files):
            if f['name'] == fname and f['crc'] == crc:
                f['size'] = max(f['size'], end)
                return i
        files.append(dict(name=fname, crc=crc, size=end))
        return len(files) - 1

    for line in expand(strip_comments(m.group(1))):
        if line.startswith(BIOS_LINES):
            continue
        r = re.match(r'ROM_REGION(16_BE)?\(\s*%s\s*,\s*"([^"]+)"\s*,\s*(.*)\)$' % NUM, line)
        if r:
            tag = r.group(3)
            if tag in IGNORED:
                cur = None
                continue
            if tag not in REGIONS:
                fail('%s: unknown region %s' % (name, tag))
            flags = r.group(4)
            cur = dict(size=int(r.group(2), 0), fill=0xff if 'ERASEFF' in flags else 0,
                       be='ROMREGION_BE' in flags or r.group(1) == '16_BE', ops=[])
            if REGIONS[tag] in regions:
                fail('%s: region %s twice' % (name, tag))
            regions[REGIONS[tag]] = cur
            order.append(REGIONS[tag])
            last = None
            continue
        if cur is None:
            continue
        r = re.match(r'(ROM_LOAD\w*)\(\s*"([^"]+)"\s*,\s*%s\s*,\s*%s\s*,\s*(.*)\)$' % (NUM, NUM), line)
        if r:
            kind = r.group(1)
            if kind not in LOADS:
                fail('%s: unknown load %s' % (name, kind))
            if 'NO_DUMP' in r.group(5):
                last = None
                continue
            crc = re.search(r'CRC\(([0-9a-fA-F]{8})\)', r.group(5))
            if not crc:
                fail('%s: %s has no CRC' % (name, r.group(2)))
            off, ln = int(r.group(3), 0), int(r.group(4), 0)
            group, skip, rev = LOADS[kind]
            idx = file_index(r.group(2), int(crc.group(1), 16), ln)
            cur['ops'].append(dict(op='load', rom=idx, pos=0, off=off, len=ln, group=group, skip=skip, rev=rev))
            last = [idx, group, skip, rev, ln]
            continue
        r = re.match(r'ROM_(CONTINUE|RELOAD)\(\s*%s\s*,\s*%s\s*\)$' % (NUM, NUM), line)
        if r:
            if last is None:
                fail('%s: %s without a load' % (name, r.group(1)))
            off, ln = int(r.group(2), 0), int(r.group(3), 0)
            pos = last[4] if r.group(1) == 'CONTINUE' else 0
            idx = last[0]
            files[idx]['size'] = max(files[idx]['size'], pos + ln)
            cur['ops'].append(dict(op='load', rom=idx, pos=pos, off=off, len=ln, group=last[1], skip=last[2], rev=last[3]))
            last[4] = pos + ln
            continue
        r = re.match(r'ROM_IGNORE\(\s*%s\s*\)$' % NUM, line)
        if r:
            if last is None:
                fail('%s: ROM_IGNORE without a load' % name)
            last[4] += int(r.group(1), 0)
            files[last[0]]['size'] = max(files[last[0]]['size'], last[4])
            continue
        r = re.match(r'ROM_FILL\(\s*%s\s*,\s*%s\s*,\s*%s\s*\)$' % (NUM, NUM, NUM), line)
        if r:
            cur['ops'].append(dict(op='fill', off=int(r.group(1), 0), len=int(r.group(2), 0), value=int(r.group(3), 0)))
            continue
        r = re.match(r'ROM_COPY\(\s*"([^"]+)"\s*,\s*%s\s*,\s*%s\s*,\s*%s\s*\)$' % (NUM, NUM, NUM), line)
        if r:
            if r.group(1) not in REGIONS:
                fail('%s: copy from %s' % (name, r.group(1)))
            cur['ops'].append(dict(op='copy', src=REGIONS[r.group(1)], srcoff=int(r.group(2), 0),
                                   off=int(r.group(3), 0), len=int(r.group(4), 0)))
            continue
        fail('%s: cannot parse %r' % (name, line))
    return dict(regions=regions, order=order, files=files)


def go_string(s):
    s = s.replace('\\"', '"')
    return '"' + s.replace('\\', '\\\\').replace('"', '\\"') + '"'


def emit(sets):
    w = []
    w.append('// SPDX-License-Identifier: BSD-3-Clause')
    w.append('// Code generated by generate.py from MAME src/mame/neogeo/neogeo.cpp; DO NOT EDIT.')
    w.append('// copyright-holders of the source: Bryan McPhail,Ernesto Corvi,Andrew Prime,Zsolt Vasvari')
    w.append('')
    w.append('package mameneogeo')
    w.append('')
    w.append('var sets = []Set{')
    for s in sets:
        w.append('\t{')
        w.append('\t\tName: %s, Parent: %s, Year: %s, Manufacturer: %s, Title: %s, Cart: %s,' % (
            go_string(s['name']), go_string(s['parent']), go_string(s['year']), go_string(s['maker']),
            go_string(s['title']), go_string(s['cart'])))
        w.append('\t\tROMs: []ROM{')
        for f in s['files']:
            w.append('\t\t\t{Name: %s, CRC: 0x%08x, Size: 0x%x},' % (go_string(f['name']), f['crc'], f['size']))
        w.append('\t\t},')
        w.append('\t\tRegions: []Region{')
        for tag in s['order']:
            r = s['regions'][tag]
            w.append('\t\t\t{ID: %s, Size: 0x%x, Fill: 0x%02x, BigEndian: %s, Ops: []Op{' % (
                tag, r['size'], r['fill'], 'true' if r['be'] else 'false'))
            for o in r['ops']:
                if o['op'] == 'load':
                    w.append('\t\t\t\t{Kind: Load, ROM: %d, FileOffset: 0x%x, Offset: 0x%x, Length: 0x%x, Group: %d, Skip: %d, Reverse: %s},' % (
                        o['rom'], o['pos'], o['off'], o['len'], o['group'], o['skip'], 'true' if o['rev'] else 'false'))
                elif o['op'] == 'fill':
                    w.append('\t\t\t\t{Kind: Fill, Offset: 0x%x, Length: 0x%x, Value: 0x%02x},' % (o['off'], o['len'], o['value']))
                else:
                    w.append('\t\t\t\t{Kind: Copy, Source: %s, FileOffset: 0x%x, Offset: 0x%x, Length: 0x%x},' % (
                        o['src'], o['srcoff'], o['off'], o['len']))
            w.append('\t\t\t}},')
        w.append('\t\t},')
        w.append('\t},')
    w.append('}')
    return '\n'.join(w) + '\n'


def main():
    if len(sys.argv) != 2:
        fail('usage: generate.py PATH/TO/neogeo.cpp')
    src = open(sys.argv[1], encoding='utf-8').read()
    resolve = carts(src)
    out = []
    for g in games(src):
        r = roms(src, g['name'])
        if r is None:
            fail('%s: no ROM_START' % g['name'])
        if not r['regions']:
            continue  # a BIOS-only system entry
        cart = resolve(g['machine'])
        if cart is None:
            fail('%s: machine %s fixes no cartridge' % (g['name'], g['machine']))
        g.update(r, cart=cart)
        out.append(g)
    sys.stdout.write(emit(out))


if __name__ == '__main__':
    main()
