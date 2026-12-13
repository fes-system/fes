#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Project pinned SingleStepTests MOO captures into the local-bus oracle table."""
import argparse
import gzip
import hashlib
from pathlib import Path
import struct

REV = "9f14df00aa67b14ac8f4d3b8e078fa558729ea06"
AL_IMMEDIATE = range(0x04, 0x40, 8)
SPEAKER_MASK = {0x0c: 3, 0x24: 0xfc}
REGISTER_BYTES = {0x41: 1, 0x49: 1, 0xb0: 2, 0xb9: 3}
SWEEP_FILES = ("90.MOO.gz", "E2.MOO.gz", "E4.MOO.gz", "E6.MOO.gz", "74.MOO.gz", "75.MOO.gz",
               "FF.0.MOO.gz", "FF.1.MOO.gz", "83.7.MOO.gz", "EB.MOO.gz",
               *(f"{op:02X}.MOO.gz" for op in (*AL_IMMEDIATE, *REGISTER_BYTES)))
SOURCES = {
    "04.MOO.gz": "10bf2a3972c2758871652a91a99cb5b1fa05496b1a0f9f3b6006f1cbd4a7c16b",
    "0C.MOO.gz": "da557c44d3b3a10e9be93e31a1b55af1e090c9a40193f82be5b5749a5447b1c3",
    "14.MOO.gz": "dc3c98a5fcc0c500f3bb8c3adff75519e2e5a84ea190bb1a4fb1705ff465e9f4",
    "1C.MOO.gz": "6132f72525a98f22f3a1463f5cf4556a48b7119f401bf6377e019dfcf6d23fe9",
    "24.MOO.gz": "27f32712261f3e59da3c8773acb7f70961e24e3cd28f8f7bbb4af8229f564999",
    "27.MOO.gz": "ab20de2d272a2f4c57626d9abf7ca6a86ad64432dc82604dfa9812348680a9e4",
    "2C.MOO.gz": "051be9dbd3777a58e383b7e6e42df404e805cdc4ba0775af32c31a156c4c42ff",
    "2F.MOO.gz": "89fbd966b30296a6c0cea8c34fa9e874a42bcaac964bc0825fcd2358ab065b00",
    "34.MOO.gz": "251e778458b66e36c215f0e3b1a09d47b4da9e84cc8a020cca67fc6e0e84c8fd",
    "37.MOO.gz": "6dabb5893ccaed53e1111e17ea997071a7599c4e45ce61273265a0fe55b81070",
    "3C.MOO.gz": "5aafc339ae0c0d566f353e8867e3ca0ea6a86667db693ad510e86a80174173bb",
    "3F.MOO.gz": "070a7cb2405ec441ef7fc235af83e864a551ea0bf1faf19cd1e877df61f91d81",
    "41.MOO.gz": "84d9c1885bbd94e5138877b149a21469707e22c50e94c1142e2c884ef0b9a07a",
    "49.MOO.gz": "7394e7f7abf196c935d9d589d2fa70767a98bda023441903f145d267cb9942ae",
    "60.MOO.gz": "4af25589cd3a7e21ce13a727e7818d38eeddbad09adb2f2084e3aa90f0799eb7",
    "61.MOO.gz": "e4db9e4fa5427b704de797117c091cd6e551fa7e8154025725167b138a5085d5",
    "69.MOO.gz": "996c8cb8a6bb4f60b106513fab148e0f77a43adfce464e752a440806b18de76f",
    "6B.MOO.gz": "f7b0cb0d363a3249aa8d11affebe82835670daa5eece556188a2bf2d6d86a5f2",
    "6C.MOO.gz": "68b4c0de484a9d9c5cc6ebda14398602a88018ef22744e7080cede3a4b8976bd",
    "6D.MOO.gz": "4614d6b9428efa59a15ab5e0259c85df1f8276df9c08e4ede86aa4d08304dc1d",
    "6E.MOO.gz": "3f6c125c9c6d9c5b7ccccd43d0816529ec045193bf007760dbf9bb5a87540e59",
    "6F.MOO.gz": "7bea1acedff2a7ca3dc2ea8247c51f3f401ecc368acb8c912f6bcba4006b5f6d",
    "70.MOO.gz": "06aac389a831c5b4fa60dc89629af558986f6cf45022314e1e77bcdb1831f7f3",
    "71.MOO.gz": "bb8f3234d061d8fe9d8863e579b7614a8fd1367f358464d6872802efa05aee63",
    "72.MOO.gz": "7eca8f9e0202b430dd661f7fa3da07535d6858e56dcd5f38d95e34261793e28c",
    "73.MOO.gz": "da7f5645dfe91fddcf2889775883c4a7a6720d9fcb5a37486d3079204a6f6f64",
    "76.MOO.gz": "adbe5905d358d26d80e9c05d1dbba92f2c6806d6b22c7edfc9c0713dcaf1a5c7",
    "77.MOO.gz": "6202a44cfe9c770288076d5d85b6f9ddf312d86af532d138d5e4090849824c0c",
    "78.MOO.gz": "04f78662601995aea9ae8060fed5376651ab93db18743abef000300100e20431",
    "79.MOO.gz": "b5634e340191a4b3a14ac4968e942541f6f29608942bf3fa3b222e5254bfabcc",
    "7A.MOO.gz": "5f5f0769a9071a4c68d5625049560bbd35bd692a5c901d3ca08f239048771afd",
    "7B.MOO.gz": "82feefff73b5909b2beccb48f17fb3152fab67f7275f40000e21b152203e1264",
    "7C.MOO.gz": "084e6758c48f04008424472ab52551361d50f53f0cded6c00bd5ff03fea45789",
    "7D.MOO.gz": "c385cf6f27204b67d70d3cd69259af64464424d760d42a0e0e9f8475edfa9141",
    "7E.MOO.gz": "60090030e2e07fcb8ea8c40ae41f01c84389851e041a1c192527c5d3bb599d23",
    "7F.MOO.gz": "1d331e2666b65a0c7f38ea981167ce350bd6e716921e80fbf28f9970a41631ca",
    "88.MOO.gz": "a2bff3d7fb3dd82e6605a0595e79f3bff973a5d7c0ee9c1babcf5156c25557f9",
    "89.MOO.gz": "1a6a71595cf302acbdd65a56d1da7503c339db59c1317281e477f1f974b2208a",
    "8A.MOO.gz": "23289e354bf85df5588714dcb1c800a68abb0b17b0489dd8724c95f441d0458a",
    "8B.MOO.gz": "e5dd8b00f130cef7f5d3a403813899a976acd92293bc30c8c997bb550a40dbad",
    "B0.MOO.gz": "254dbf5ba3ae85f1b8c1532b3e36813fa9c18752fc35d6fd42aea2ed911c6f75",
    "B8.MOO.gz": "fae795c4f4f9589531543a1b08f7a0e19e40e924e0d0eb9cf92392c6252e24e2",
    "B9.MOO.gz": "4fe3ee4302eed1e967c878b6ade0755db172eb1428655a345e485be154235308",
    "BA.MOO.gz": "802342806c81d4003dcaf8c8d7381f2f80ef3808e3f2b17d788c65b11a16be62",
    "BB.MOO.gz": "684bd1ba84ae8605fcbcb7a4208d9663d473a58c15f6192f7bba01fbe7463442",
    "BC.MOO.gz": "4a0ed1a6a51a5ee12814488abaa6bc045c710804dc77f0a3c64bc8cd41b90bb3",
    "BD.MOO.gz": "b5ef9e5cfcc94d6379292878ff697714b7056f9f180d4e4258171ca182edb467",
    "BE.MOO.gz": "7aa334ca3ab6ed27c0cd61743e3f3da0fdcc4d3b8afb9508e9dce26d6d3c0919",
    "BF.MOO.gz": "8f95cef4762b9dc9893bf204e6e8270cad7c0a2a2bfabf42ff6158b849778b17",
    "EB.MOO.gz": "632193471b36fb499c1c049fee7304f236930746ae4d8f4dfc62da01fdce07f8",
    "74.MOO.gz": "04ac839831ec5dc1eb1b09a56b1ce0fe73b77f6e8444663082e4dc678f798d7a",
    "75.MOO.gz": "79152bd4ee2583d7ef0e6fed4c5291f9abee5d55c9bf9cb648f2787cbf8b7baa",
    "83.7.MOO.gz": "1eef067d36d2cde91931aaa2c0da1cd68c640b220ea8391fd0eafb1637cf15f8",
    "90.MOO.gz": "e3de903bcd733ed6aaee5d908572eb309de0116cc7d1702998f5ec99e689ba54",
    "9B.MOO.gz": "1ca35366b44b1481cde4c52de0e40aee388e35e0ec8e58413f47d9652f19287c",
    "9C.MOO.gz": "82cdc4509fbd43e47c441baa191546ac27dae0b4ca799775e4eaac6b686f37b1",
    "9D.MOO.gz": "4d3943253b5e7e0858b216110b21e01afb70f98b06f0901c0c94bfc8695f8209",
    "C8.MOO.gz": "5e6429787d09ea75b1fc210d3e1b36b62d67ab823d198279c457731ca834432f",
    "C9.MOO.gz": "3da3d14166d44cd6abfa7c01f1a314bc7b37c5fd4b1899f4be012035b9f506fd",
    "D4.MOO.gz": "d8e8cee170b1181af65498c4e5768cd62f071eecd58ec46ee64e8b2acc995043",
    "D5.MOO.gz": "31a9ad2b5ec40fd9cc214784c7212b988e952a38353cd532a2efe29b50ebcda7",
    "D7.MOO.gz": "1b56035c1e024c7ffb758fbba22e3529b8fac42f32a79302462565399c0b3bfc",
    "D8.MOO.gz": "4fb3540180b6d30e9eb3cb958c6ff81f5be6bb4aac588d682f2dda82b7a3dc4d",
    "E0.MOO.gz": "78719c9c5d90fc4f56bf1bcca1701f185fdcbe64e0d140a6a66a96f544b1097c",
    "E1.MOO.gz": "630d47dd4afb28b7b355355af9412e1a6e8cd3d0dca067fb5a57118a5557696c",
    "E2.MOO.gz": "3a7255b71fbb9ae205e71e8e23c4815ec21c5282d28bac14c1e6d3014db50d3f",
    "E3.MOO.gz": "26b0746fdad56e5c260a78931eab719e83cb68a3b9c359b17f703db06dc8601e",
    "E4.MOO.gz": "85835d74d6ee24f51ebbc5c6a6fb8428a5f943482d6c3fee7aad8fa6dfe1ff18",
    "E5.MOO.gz": "9efdbf5652b27fbc516a3b4a8338b2b653effbdb03c45e2403d32b62e9214366",
    "E6.MOO.gz": "480bce9b9e4a5447c664dc5a08eb282d9291f1e03be45e8da013676a3b224ba4",
    "E7.MOO.gz": "e163ff1271d61ed9e4cbf6a0150ca3e7b1c756ce7cbcd189e4312eb77b70b729",
    "EC.MOO.gz": "a2b9fcc198d51e502cb369a999f140299f7fc73d9ecf9e970c17cd87ecf0aa95",
    "ED.MOO.gz": "cf53b57f66bd1f7d8870efb73c315d3792d84f2b0005d9b2a7621ad0703d9172",
    "EE.MOO.gz": "317c83e132a3daab822f2620279f776196dc78f27925371343e1426b95d6504d",
    "EF.MOO.gz": "56bde41c9abf18d2aa22cf2a624a19609ee9279359bac37916b84bdd1a88d50b",
    "F6.4.MOO.gz": "c215237a74bb7271a3e4446658b013e26bad4ec2f015b8f2440a499e52b10348",
    "F6.5.MOO.gz": "8dc28ac54cd86d4581326e19db32d08a320af8c6ffa9edadd44af89261e18c79",
    "F6.6.MOO.gz": "a68f056aaee52e55a8d40b852cd36b1b74ac11e9a4a51b5a003cfcd914f3ec3e",
    "F6.7.MOO.gz": "2f2afe7524d3bd1814a9f840bd4543eedc6914c40efc632763157f34b9394d49",
    "F7.4.MOO.gz": "85b30e1d815063325377b34acaa40f45c6c6453e9b08fc5ffbd902a835f2de7e",
    "F7.5.MOO.gz": "b5d101bc16617cef934414ec83649921f340f89f9e1d6c9d3f331fa48dc708c2",
    "F7.6.MOO.gz": "e35548e8fe9af0ccd01e378535be64320efc9402d4991cbe7d37a093dd29548b",
    "F7.7.MOO.gz": "79e40bf32f1d227b811fa242efced68aa4859311d7a94d117171bcbd32030889",
    "FF.0.MOO.gz": "fe80a3b132671b3c06f5cee5c7842143a3f430281c7784a387e9b37f032dd340",
    "FF.1.MOO.gz": "9f109aa7438167ac129dc74b89164825cfe60616601faca42d4ae73e1ae094c3",
    "revocation_list.txt": "219381caae2bd5f86d616fd9ee7309193c1dc254589ef032c0059dd42db3716f",
}


def chunks(data):
    pos = 0
    while pos < len(data):
        tag, count = struct.unpack_from("<4sI", data, pos)
        pos += 8
        if pos + count > len(data):
            raise ValueError(f"{tag!r} exceeds its container")
        yield tag, data[pos:pos + count]
        pos += count


def registers(state):
    payload = dict(chunks(state))[b"REGS"]
    mask, = struct.unpack_from("<H", payload)
    names = ("ax", "bx", "cx", "dx", "cs", "ss", "ds", "es",
             "sp", "bp", "si", "di", "ip", "flags")
    return dict(zip((n for i, n in enumerate(names) if mask & (1 << i)),
                    (v for v, in struct.iter_unpack("<H", payload[2:])), strict=True))


def states(data, memory_base=0):
    count, = struct.unpack_from("<I", data)
    if len(data) != 4 + 15 * count:
        raise ValueError("invalid cycle data size")
    for pins, addr, _, _, _, _, value, status, phase, _, _ in struct.iter_unpack(
        "<BIBBBBHBBBB", data[4:]
    ):
        # The 82288 has already latched address/BHE on Ts. Later pin
        # values may advertise the next cycle, so they are not checked.
        if phase == 1:
            lanes = (int(not (pins & 2)) << 1) | int(not (addr & 1))
            if status in (5, 6):
                addr -= memory_base
            yield f"1{status:x}{addr:06x}{lanes:x}0000"
        elif phase == 2:
            yield f"200000000{value:04x}"
        elif phase == 0:
            yield "0000000000000"
        else:
            raise ValueError(f"unknown T-state {phase}")


def checked(path):
    data = path.read_bytes()
    if hashlib.sha256(data).hexdigest() != SOURCES[path.name]:
        raise ValueError(f"{path} does not match the pinned capture")
    return data


def dos_key(opcode, code, initial):
    """Choose representative inputs in file order, independently of timing."""
    sp = initial["sp"]
    if opcode in (0x27, 0x2f, 0x37, 0x3f):
        # Both sides of the digit, borrow, sign and carry boundaries.
        al = initial["ax"] & 255
        return al if al in (0, 5, 6, 9, 10, 0x7a, 0x80, 0x99, 0x9a, 0xfa) else None
    if opcode in (0x60, 0x61):
        return sp & 1, sp < 16 if opcode == 0x60 else sp > 0xfff0
    if 0x6c <= opcode <= 0x6f:
        # Cover both repeat encodings, a zero count, and all memory
        # and port alignments. Keep long repeats in the expanded run.
        if code[0] != opcode:
            if initial["cx"] == 0:
                return code[0], 0
            if not 2 <= initial["cx"] <= 8:
                return None
        return code[0], initial["si" if opcode & 2 else "di"] & 1, initial["dx"] & 1
    if opcode in (0x9c, 0x9d):
        return sp & 1
    if opcode == 0xc8:
        level = code[3] & 31
        if level < 2:
            return level, sp & 1
        if level in (2, 3, 31):
            return level, sp & 1, initial["bp"] & 1
        return None
    if opcode == 0xc9:
        return initial["bp"] & 1
    if opcode in (0xd4, 0xd5):
        return code[1] if code[1] in (0, 1, 2, 10, 16, 255) else None
    if opcode == 0xd7:
        return code[0], (initial["bx"] + (initial["ax"] & 255)) & 1
    if opcode in (0x69, 0x6b, 0xd8, 0xf6, 0xf7):
        mod, rm = code[1] >> 6, code[1] & 7
        return mod, rm < 4 and mod != 3, mod == 0 and rm == 6
    return 0  # WAIT


def full_registers(directory, revoked, args):
    # B9 already belongs to the original sweep. Keep the other seven
    # MOV r16,imm16 files separate for out-of-sample comparisons.
    ports = args.ports or args.port_sample
    branches = args.branches or args.branch_sample
    dos = args.dos_ops or args.dos_sample
    if args.divide_faults:
        counts = {}
    elif dos:
        counts = {0x27: 5000, 0x2f: 5000, 0x37: 5000, 0x3f: 5000,
                  0x60: 4853, 0x61: 4831, 0x6c: 1652, 0x6d: 1559, 0x6e: 1652, 0x6f: 1563,
                  0x9b: 5000, 0x9c: 4847, 0x9d: 4850,
                  0xc8: 3959, 0xc9: 3769, 0xd4: 4834, 0xd5: 4845, 0xd7: 4379, 0xd8: 3927}
    elif branches:
        # JE, JNE and LOOP are already in the original sweep.
        counts = {op: 5000 for op in range(0x70, 0x80) if op not in (0x74, 0x75)}
        counts.update({0xe0: 4849, 0xe1: 4846, 0xe3: 4847})
    elif args.mov_imm:
        counts = {op: 5000 for op in range(0xb8, 0xc0) if op != 0xb9}
    elif ports:
        # E4 and E6 are in the original sweep.
        counts = {0xe5: 4853, 0xe7: 4846, 0xec: 4846, 0xed: 4852, 0xee: 4847, 0xef: 4847}
    else:
        counts = {0x88: 4391, 0x89: 4370, 0x8a: 4391, 0x8b: 4358}
    # No prefix or a single segment override. Preserve physical
    # addresses, all segment selectors and all eight general registers.
    order = ("ax", "cx", "dx", "bx", "sp", "bp", "si", "di")
    files = {f"{op:02X}": expected for op, expected in counts.items()}
    if args.divide_faults:
        files.update({"F6.6": 2063, "F6.7": 2416, "F7.6": 2091, "F7.7": 2548})
    elif dos:
        # Keep each F6/F7 extension separate for input checks and sample selection.
        files.update({"69": 3950, "6B": 3946,
                      "F6.4": 3968, "F6.5": 3967, "F6.6": 1904, "F6.7": 1552,
                      "F7.4": 3934, "F7.5": 3930, "F7.6": 1847, "F7.7": 1389})
    for name, expected in files.items():
        opcode = int(name[:2], 16)
        emitted = 0
        seen = set()
        data = checked(directory / f"{name}.MOO.gz")
        for tag, record in chunks(gzip.decompress(data)):
            if tag != b"TEST":
                continue
            index, = struct.unpack_from("<I", record)
            parts = dict(chunks(record[4:]))
            digest = parts[b"HASH"].hex()
            code = parts[b"BYTS"][4:]
            prefix = int(code[0] in (0x26, 0x2e, 0x36, 0x3e))
            if prefix and (args.divide_faults or (dos and opcode != 0xd7)):
                continue
            if 0x6c <= opcode <= 0x6f:
                prefix = int(code[0] in (0xf2, 0xf3))
                if len(code) != prefix + 2:
                    continue
            if opcode in (0x27, 0x2f, 0x37, 0x3f, 0x60, 0x61, 0x9b, 0x9c, 0x9d, 0xc9, 0xd7):
                if len(code) != prefix + 2:
                    continue
            if opcode == 0xc8 and len(code) != 5:
                continue
            if (branches or opcode in (0xd4, 0xd5)) and (prefix or len(code) != 3):
                continue
            if args.mov_imm and (prefix or len(code) != 4):
                continue
            if ports and (prefix or len(code) != (2 if opcode & 8 else 3)):
                continue
            exception = parts.get(b"EXCP")
            if digest in revoked or code[prefix] != opcode or code[-1] != 0xf4:
                continue
            if args.divide_faults != (exception is not None) or (exception is not None and exception[0] != 0):
                continue
            initial = registers(parts[b"INIT"])
            final = {**initial, **registers(parts[b"FINA"])}
            emitted += 1
            cycles = list(states(parts[b"CYCL"]))
            if args.branch_sample:
                # Choose the first taken and untaken cases in file order.
                # A zero displacement would make the two IPs identical.
                taken = final["ip"] != (initial["ip"] + 3) & 0xffff
                if code[1] == 0 or taken in seen:
                    continue
                seen.add(taken)
            if args.port_sample:
                # The first even, odd and FFFFh start port. Derive the
                # class from the instruction and registers before replay.
                port = initial["dx"] if opcode & 8 else code[1]
                key = (port & 1, port == 0xffff)
                if key in seen:
                    continue
                seen.add(key)
            if args.dos_sample:
                key = dos_key(opcode, code, initial)
                if key is None or key in seen:
                    continue
                seen.add(key)
            if args.mov_sample:
                # Take the first test of each addressing class and lane
                # sequence, independently of any timing result.
                mod, rm = divmod(code[prefix + 1], 64)
                rm &= 7
                kind = 'reg' if mod == 3 else 'direct' if mod == 0 and rm == 6 else 'pair' if rm < 4 else 'base'
                lanes = tuple(c[8] for c in cycles if c[:2] in ("15", "16"))
                key = (prefix, mod, kind, lanes)
                if key in seen:
                    continue
                seen.add(key)
            values = [initial[k] for k in ("cs", "ip", "flags", "ds", "ss", "es", *order)]
            values.extend(final[k] for k in ("ip", "flags", *order))
            if args.divide_faults:
                values.append(final["cs"])
            print(f"{opcode:02x} {index} {digest}", *(f"{v:04x}" for v in values), *cycles)
        if emitted != expected:
            raise ValueError(f"incomplete captures for {name}: {emitted}")
        if args.branch_sample and len(seen) != 2:
            raise ValueError(f"missing branch outcome for {opcode:02x}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture_directory", type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--sweep", action="store_true",
                      help="all supported unprefixed cases, including known timing disagreements")
    mode.add_argument("--all-al", action="store_true", help="include all 40,000 AL immediate captures")
    mode.add_argument("--port-sample", action="store_true", help="compact offline port regression")
    mode.add_argument("--ports", action="store_true", help="word immediate and DX-addressed IN/OUT timing suite")
    mode.add_argument("--mov-imm", action="store_true", help="held-out MOV r16,imm16 timing suite")
    mode.add_argument("--branches", action="store_true", help="held-out Jcc, LOOPcc and JCXZ timing suite")
    mode.add_argument("--branch-sample", action="store_true", help="compact offline branch regression")
    mode.add_argument("--mov-rm", action="store_true", help="separate MOV r/m timing suite")
    mode.add_argument("--mov-sample", action="store_true", help="compact offline MOV r/m regression")
    mode.add_argument("--dos-ops", action="store_true", help="stack, flags, arithmetic, string I/O, XLAT, WAIT and ESC captures")
    mode.add_argument("--dos-sample", action="store_true", help="compact offline DOS opcode regression")
    mode.add_argument("--divide-faults", action="store_true", help="unprefixed F6/F7 divide-error bus cycles and saved state")
    args = parser.parse_args()
    directory = args.capture_directory
    revoked = set(checked(directory / "revocation_list.txt").decode("ascii").splitlines())
    print(f"# SingleStepTests/80286 {REV}")
    if args.divide_faults:
        print("# opcode index hash CS IP FLAGS DS SS ES GPRs final_IP final_FLAGS final_GPRs final_CS per-clock-T-state records")
        full_registers(directory, revoked, args)
        return
    if (args.mov_rm or args.mov_sample or args.mov_imm or args.ports or args.port_sample
            or args.branches or args.branch_sample or args.dos_ops or args.dos_sample):
        print("# opcode index hash CS IP FLAGS DS SS ES GPRs final_IP final_FLAGS final_GPRs per-clock-T-state records")
        full_registers(directory, revoked, args)
        return
    print("# opcode index hash CS IP AL CX FLAGS final_IP final_AL final_CX final_FLAGS per-clock-T-state records")
    for name in SWEEP_FILES:
        opcode = int(name[:2], 16)
        emitted = 0
        cx_cases = 0
        branch_counts = [0, 0, 0]
        jump_counts = [0, 0, 0, 0]
        # Fall-through, the backward target used by the game loop, and
        # other targets (even/odd) outside the initial fetch window.
        jcc_limits = (16, 4, 4, 4) if opcode == 0x74 else (8, 4, 4, 4)
        loop_delta = -9 if opcode == 0x74 else -4
        jcc_counts = [0] * len(jcc_limits)
        for tag, record in chunks(gzip.decompress(checked(directory / name))):
            if tag != b"TEST":
                continue
            index, = struct.unpack_from("<I", record)
            parts = dict(chunks(record[4:]))
            digest = parts[b"HASH"].hex()
            actual = parts[b"BYTS"][4:]
            if opcode == 0x90:
                matches = actual == b"\x90\xf4"
            elif opcode in REGISTER_BYTES:
                matches = (len(actual) == REGISTER_BYTES[opcode] + 1 and
                           actual[0] == opcode and actual[-1] == 0xf4)
            elif opcode in AL_IMMEDIATE or opcode in (0x74, 0x75, 0xe2, 0xe4, 0xe6, 0xeb):
                matches = len(actual) == 3 and actual[0] == opcode and actual[2] == 0xf4
                if matches and not args.sweep and opcode in (0xe4, 0xe6):
                    # PIT2 count, PIT control and AT port B use both byte lanes.
                    matches = actual[1] in (0x42, 0x43, 0x61)
            elif opcode == 0xff:
                # The replay seeds and checks the full CX register. Take
                # every unprefixed FF C1 / FF C9 as well as direct DS words.
                direct, cx = (0x06, 0xc1) if name == "FF.0.MOO.gz" else (0x0e, 0xc9)
                matches = (actual == bytes((0xff, cx, 0xf4)) or
                           (len(actual) == 5 and actual[:2] == bytes((0xff, direct))
                            and actual[-1] == 0xf4 and actual[2:4] != b"\xff\xff"))
            elif opcode == 0x83:
                # CMP word [d16], sign-extended immediate byte.
                matches = (len(actual) == 6 and actual[:2] == b"\x83\x3e"
                           and actual[-1] == 0xf4 and actual[2:4] != b"\xff\xff")
            if digest in revoked or b"EXCP" in parts or not matches:
                continue
            initial = registers(parts[b"INIT"])
            final = {**initial, **registers(parts[b"FINA"])}
            memory_base = 0
            if opcode == 0xff and len(actual) == 3:
                cx_cases += 1
            elif args.sweep:
                if opcode in (0xff, 0x83):
                    memory_base = initial["ds"] << 4
            elif opcode in AL_IMMEDIATE and not args.all_al:
                # Cover every OR AL,03h and AND AL,FCh, plus a bounded
                # sample of each remaining accumulator operation.
                if opcode in SPEAKER_MASK:
                    if actual[1] != SPEAKER_MASK[opcode]:
                        continue
                elif emitted == 16:
                    break
            elif opcode == 0xeb:
                # Four forward and backward jumps to each target parity.
                delta = 2 + int.from_bytes(actual[1:2], "little", signed=True)
                kind = 2 * (delta < 0) + ((initial["ip"] + delta) & 1)
                if abs(delta) < 8 or jump_counts[kind] == 4:
                    continue
                jump_counts[kind] += 1
            elif opcode == 0xe2:
                target_odd = (initial["ip"] + 2 + actual[1]) & 1
                branch_kind = 0 if initial["cx"] == 1 else 1 + target_odd
                if branch_counts[branch_kind] == (2 if branch_kind == 0 else 8):
                    continue
                branch_counts[branch_kind] += 1
            elif opcode in (0x74, 0x75):
                ip = initial["ip"]
                delta = 2 + int.from_bytes(actual[1:2], "little", signed=True)
                target = (ip + delta) & 0xffff
                taken = bool(initial["flags"] & 0x40) == (opcode == 0x74)
                if not taken:
                    kind = 0
                elif delta == loop_delta:
                    kind = 1
                elif abs(delta) >= 8:
                    kind = 2 + (target & 1)
                else:
                    continue
                if jcc_counts[kind] == jcc_limits[kind]:
                    continue
                jcc_counts[kind] += 1
            elif opcode in (0xff, 0x83):
                if initial["ip"] & 1 or initial["ip"] >= 0xfff0:
                    continue
                # This pinned DEC case starts the operand cycle one clock
                # before the other even operand captures. Keep it open.
                if digest == "7a57cfdf117daa3f627cf72a5fd5272fbe73f8f9":
                    continue
                memory_base = initial["ds"] << 4
            cycles = list(states(parts[b"CYCL"], memory_base))
            if not args.sweep and opcode == 0x83:
                operand = int.from_bytes(actual[2:4], "little")
                addresses = [int(cycle[2:8], 16) for cycle in cycles if cycle.startswith("15")]
                expected = [operand, operand + 1] if operand & 1 else [operand]
                if addresses != expected:
                    continue
            print(f"{opcode:02x} {index} {digest} {initial['cs']:04x} {initial['ip']:04x} "
                  f"{initial['ax'] & 255:02x} {initial['cx']:04x} {initial['flags']:04x} "
                  f"{final['ip']:04x} {final['ax'] & 255:02x} {final['cx']:04x} {final['flags']:04x}",
                  *cycles)
            emitted += 1
            if not args.sweep and (opcode == 0x90 or opcode in REGISTER_BYTES) and emitted == 16:
                break
        if opcode == 0xff and cx_cases != 112:
            raise ValueError(f"incomplete CX captures for {name}: {cx_cases}")
        if args.sweep:
            # Counts are independent of whether the current RTL matches.
            expected = {"41.MOO.gz": 1000, "49.MOO.gz": 1000,
                        "90.MOO.gz": 1000, "E2.MOO.gz": 4848, "E4.MOO.gz": 4847,
                        "E6.MOO.gz": 4847, "EB.MOO.gz": 3964, "FF.0.MOO.gz": 224,
                        "FF.1.MOO.gz": 224, "83.7.MOO.gz": 109}.get(name, 5000)
            if emitted != expected:
                raise ValueError(f"incomplete sweep for {name}: {emitted}")
            continue
        if opcode in REGISTER_BYTES and emitted != 16:
            raise ValueError(f"incomplete register sample for {name}: {emitted}")
        if opcode in AL_IMMEDIATE:
            expected = 5000 if args.all_al else 13 if opcode in SPEAKER_MASK else 16
            if emitted != expected:
                raise ValueError(f"incomplete AL captures for {name}: {emitted}")
        if opcode == 0xeb and jump_counts != [4, 4, 4, 4]:
            raise ValueError(f"incomplete short JMP captures: {jump_counts}")
        if opcode == 0xe2 and branch_counts != [2, 8, 8]:
            raise ValueError(f"incomplete branch captures: {branch_counts}")
        if opcode in (0x74, 0x75) and tuple(jcc_counts) != jcc_limits:
            raise ValueError(f"incomplete {opcode:02x} captures: {jcc_counts}")
        if opcode == 0xff and emitted - cx_cases != (112 if name == "FF.0.MOO.gz" else 111):
            raise ValueError(f"incomplete direct memory captures for {name}: {emitted - cx_cases}")
        if opcode == 0x83 and emitted != 109:
            raise ValueError(f"incomplete direct CMP captures: {emitted}")
        if opcode in (0xe4, 0xe6) and emitted != (44 if opcode == 0xe4 else 52):
            raise ValueError(f"incomplete speaker port captures for {name}: {emitted}")
        if not emitted:
            raise ValueError(f"no applicable captures: {name}")


if __name__ == "__main__":
    main()
