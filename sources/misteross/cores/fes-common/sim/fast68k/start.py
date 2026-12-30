#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Makes an image of gen.py or gen_dense.py start with the caches as CACR says, and through paging.S if that is given.

  start.py IMAGE OUT CACR [PAGING]
"""
import struct, sys
b=bytearray(open(sys.argv[1],'rb').read()); c=int(sys.argv[3],0)
def w(*v): return b"".join(struct.pack(">H",x) for x in v)
def l(v): return struct.pack(">I",v)
b[0x500:0x506]=w(0x4EF9)+l(0x6000)
s=w(0x203C)+l(c)+w(0x4E7B,2,0x46FC,0,0x4EF9)+l(0x10000); b[0x6000:0x6000+len(s)]=s
b[0x7C:0x80]=l(0x6100); s=w(0xF4F8,0x33FC,1)+l(0xFFFFF8)+w(0x60FE); b[0x6100:0x6100+len(s)]=s
s=w(0x23EF,2)+l(0xFFFFEC)+w(0x23EF,6)+l(0xFFFFE8)+w(0x23EF,10)+l(0xFFFFE4)+w(0x33FC,2)+l(0xFFFFF0)+w(0x60FE); b[0x6200:0x6200+len(s)]=s
for v in range(2,256):
    if b[4*v:4*v+4]==bytes(4): b[4*v:4*v+4]=l(0x6200)
if len(sys.argv)>4:
    p=open(sys.argv[4],'rb').read(); b[0x6300:0x6300+len(p)]=p; assert len(p)<0xC00
    b[0x500:0x506]=w(0x4EF9)+l(0x6300)
open(sys.argv[2],'wb').write(b)
