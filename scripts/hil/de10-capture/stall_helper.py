"""Positive gameplay HUD and read-only FPGA telemetry for the managed soak."""
import base64
import json
from pathlib import Path
import subprocess
import sys
import zlib

FES = Path(__file__).resolve().parents[3]

# Quantized signatures from the three verified red Wolf menus in the
# 20170996b9 first physical run. Other guest screens never receive Enter.
MENU_REFERENCES = {name: zlib.decompress(base64.b85decode(code))
                   for name, code in {'new-game': b'c-qxfF%p9?4AW!0dGjm66ee%}L73ROvH96eQo3*@fgbH03NQ(uEGr4om%t~q2xd48R}ThDV3@-@YyrFZj1lfVZWx1vND5^lp|<`sB+Que!_$=FhOljx1<P)=Q`Y?jBIFM@A#z^K`ut21G8gwgS<fg@)%^aVM=rJXU~PW!N-(aL@ow;lmO_pB6U$F@4{&Krv{<LwGf-Eo!|6@%M4q&+>R{R7mj{V-$oq5vxAoL<qsF>w(MyALIG)7|rrRLwqIC&{dYTd<XiIzo!>9bg', 'episode-one': b'c-qyKF^<C^5JgE7F7hkrd<u6o(Jvx#i&W_>ZGkxT4h(jptZmrsb|iv>9>dI^!3Naw*B$Glj75eke{R4t<HK^k3-v&rA6cFk0i1x#P1a`&TgG3FfKdbDw(56T@895*Lh?wmiHFWNSh%je;OJv~#u81Lk(L-!gs#O;7=hEG?x!V`uwqJz1@i;`MHr-K(I<=~NJ4P=IfLyAH|c{;Y;`zLL;U(c22;Wjx|~zbIw<Ezg6`_nGs)9E3O6;_OVBvMuPr6|t&R2$(fnK!pvtHF0?AItb`lidQ0XvrV=i@Zss`9`E>5k*Xd`KoHMf=?4(s;TqKen)ARZ%~WX<JWicX7OS|btta*ONnM%r!);Z;D^9#uQKDGE!eC%ougcr-!V!q6I?!Pd8HHISgKSGLupjG%XbyRh}%t~!@e>pPS97iP>{m4uPE=KS&L`35wd6Eg', 'difficulty': b'c-rk$y9&cF3{<E7$W8UuuTYkFNjwDn6CFFHV5sm{S9V?y90;U^4mo3;6fR11F#%4T_!YutF(Jk#4vg3#L{9u_5R3g-mqzBmnx-mr%>Oho9}+t_XOxtu$|2_^u^YvTDv9q#Zv@qKNlZ&#Eop5Z#m-2bk)q8{$d}vR>>sf2Wi58zi+K2_2mH7v@p~=40wRzUY<58AcfPg9ea<r~84P{{_L8mK`Y1yj{Z^MZ#9uobCw72{brXRsVf`cc0RBuC&;'}.items()}


def screen_state(frame):
    from scripts import pc386_wfw as wfw
    im = wfw.picture(frame)
    def fraction(box, test):
        x1, y1, x2, y2 = box
        vals = [test(*im.pixel(x, y)) for y in range(y1,y2,4) for x in range(x1,x2,4)]
        return sum(vals) / len(vals)
    # The status panel holds blue tiles, white headings and the face portrait.
    if (fraction((22,397,610,468), lambda r,g,b: b>65 and b>r+55 and b>g+55) > .38
        and fraction((22,395,610,425), lambda r,g,b: min(r,g,b)>130) > .05
        and fraction((270,397,320,468), lambda r,g,b: r>90 and r>g+20 and g>b+12) > .09):
        background = im.pixel(2,2)
        content = fraction((30,20,610,365), lambda r,g,b: max(abs(a-v) for a,v in zip((r,g,b), background)) > 22)
        return 'gameplay' if content > .43 else 'level-loading'
    current = bytes((r//64)*36+(g//48)*6+b//48 for y in range(10,470,12)
                    for x in range(10,635,14) for r,g,b in [im.pixel(x,y)])
    for name, reference in MENU_REFERENCES.items():
        if sum(a != b for a,b in zip(current, reference))/len(reference) <= .045:
            return name
    return 'unknown'


def wolf_hud(frame):
    return screen_state(frame) == 'gameplay'


def snapshot(ssh):
    cmd = [sys.executable, str(FES / 'sources/misteross/scripts/pc386_cpu_status.py'), '--ssh', str(ssh), 'snapshot']
    return json.loads(subprocess.check_output(cmd, stderr=subprocess.DEVNULL, timeout=25))
