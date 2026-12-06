"""Replay the P5 Quake disk under a Pentium QEMU/ISA VGA/SB2 reference."""
import argparse
from collections import Counter
import array
import json
import re
import shutil
import subprocess
import sys
import time
import wave
from pathlib import Path

import quake_disk as fixture
import quake_run as board


def wave_windows(path, start, end):
    with path.open('rb') as handle, wave.open(handle, 'rb') as wav:
        channels, rate = wav.getnchannels(), wav.getframerate()
        if wav.getsampwidth()!=2 or channels!=2 or rate!=44100:
            raise ValueError('unexpected QEMU mixer format')
        wav.readframes(1)
        data_start = handle.tell()-channels*2
        # QEMU buffers WAV writes. Discard one second at either endpoint.
        first = (start-data_start+channels*2-1)//(channels*2)+rate
        last = (end-data_start)//(channels*2)-rate
        if first < 0 or last > wav.getnframes() or first>=last:
            raise ValueError('invalid WAV offsets from the game frame callbacks')
        wav.setpos(first)
        size = rate//10
        loud = 0
        for _ in range((last-first)//size):
            samples = array.array('h', wav.readframes(size))
            if sys.byteorder!='little': samples.byteswap()
            loud += sum(x*x for x in samples) >= len(samples)*450**2
        return {'rate_hz':rate, 'channels':channels, 'sample_frames':wav.getnframes(),
                'frame_gate_wav_offsets':[start,end], 'trimmed_100ms_windows':(last-first)//size,
                'loud_windows':loud}


def tool_inputs(args, plugin_source, plugin, profile=False):
    inputs = [args.qemu, args.rom_dir/'bios.bin', args.rom_dir/'vgabios-stdvga.bin',
              args.header_dir/'qemu-plugin.h', plugin_source, plugin]
    if profile:
        inputs.extend((plugin_source.with_name('quake_workload.c'), plugin.with_name('workload.so')))
    hashes = {p.name:fixture.sha(p) for p in inputs}
    lock = json.loads(fixture.REFERENCE.read_text())
    expected = ((args.qemu.name, 'qemu_sha256'), ('bios.bin','system_bios_sha256'),
                ('vgabios-stdvga.bin','vga_option_rom_sha256_at_c0000'))
    if any(hashes[key]!=lock[field] for key,field in expected):
        raise ValueError('QEMU or PC BIOS differs from the Pentium reference')
    return hashes


def reference(args):
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    source = args.fixture/'boot.img'
    media = json.loads((args.fixture/'fixture.json').read_text())
    fixture.verify(source,media)
    if board.qconsole(source):
        raise ValueError('expected a fresh benchmark fixture')
    disk, wav, trace = out/'saved.img', out/'audio.wav', out/'frames.txt'
    shutil.copyfile(source,disk)
    shutil.copyfile(args.fixture/'fixture.json',out/'fixture.json')
    plugin_source = Path(__file__).with_name('quake_frame_trace.c')
    plugin = out/'frames.so'
    glib = subprocess.check_output(['pkg-config','--cflags','glib-2.0'],text=True).split()
    subprocess.run(['cc','-shared','-fPIC','-O2','-I',args.header_dir,*glib,plugin_source,'-o',plugin],check=True)
    if args.workload_profile:
        subprocess.run(['cc','-shared','-fPIC','-O2','-I',args.header_dir,*glib,
                        plugin_source.with_name('quake_workload.c'),'-o',out/'workload.so'],check=True)
    (out/'inputs.json').write_text(json.dumps(tool_inputs(args,plugin_source,plugin,args.workload_profile),indent=2)+'\n')
    bios, vga = args.rom_dir/'bios.bin', args.rom_dir/'vgabios-stdvga.bin'
    cylinders, heads, sectors = media['geometry']
    cmd = [str(args.qemu),'-L',str(args.rom_dir),'-machine','pc,hpet=off','-accel','tcg',
           '-cpu','pentium,apic=off','-m','16','-nodefaults','-display','none',
           '-bios',str(bios),'-device','isa-vga','-device',f'loader,file={vga},addr=0xc0000,force-raw=on',
           '-drive',f'file={disk},format=raw,if=none,id=os,cache=directsync','-device',
           f'ide-hd,drive=os,bus=ide.0,unit=0,cyls={cylinders},heads={heads},secs={sectors},bios-chs-trans=none',
           '-audiodev',f'wav,id=sound,path={wav}','-device','sb16,audiodev=sound,iobase=0x220,irq=5,dma=1,version=0x201',
           '-chardev',f'file,id=debug,path={out}/debug.log','-device','isa-debugcon,iobase=0xe9,chardev=debug',
           '-no-reboot','-nic','none','-boot','c','-rtc','base=1996-01-01T12:00:00,clock=vm',
           '-qmp','stdio','-S','-plugin',f'{plugin},out={trace},wav={wav}']
    if args.workload_profile:
        cmd += ['-plugin',f'{out}/workload.so,out={out}/workload.txt']
    (out/'command.json').write_text(json.dumps(cmd,indent=2)+'\n')
    with (out/'stderr').open('w') as err, subprocess.Popen(cmd,stdin=subprocess.PIPE,stdout=subprocess.PIPE,
                                                           stderr=err,text=True) as proc:
        def request(name, arguments=None):
            proc.stdin.write(json.dumps({'execute':name,'arguments':arguments or {}})+'\n')
            proc.stdin.flush()
            for line in proc.stdout:
                packet = json.loads(line)
                if 'return' in packet: return packet['return']
                if 'error' in packet: raise ValueError(packet['error'])
            raise ValueError('QEMU exited before responding to '+name)

        def hmp(command):
            return request('human-monitor-command',{'command-line':command})

        def key(k):
            hmp('sendkey '+k+' 45')
            time.sleep(.11)

        if 'QMP' not in json.loads(proc.stdout.readline()): raise ValueError('missing QMP')
        request('qmp_capabilities')
        request('cont')
        deadline = time.monotonic()+args.timeout
        try:
            registers = None
            score_at = None
            last_quit = None
            while time.monotonic()<deadline:
                time.sleep(.35)
                if not trace.exists() or not trace.stat().st_size: continue
                rows = trace.read_text().splitlines()
                if registers is None and len(rows)>10:
                    regs = hmp('info registers')
                    if re.search(r'(?m)^CS =\w+ 10000000',regs):
                        registers = regs
                        (out/'guest.regs').write_text(regs)
                        (out/'bda.txt').write_text(hmp('xp /1xb 0x449'))
                if b' EXIT\n' in (out/'debug.log').read_bytes():
                    break
                if score_at is None:
                    if len(rows)!=1946: continue
                    fields=[row.split() for row in rows]
                    if any(len(row)!=3 or not row[2].isdigit() for row in fields): continue
                    anchors=[(kind,offset,int(ordinal)) for kind,offset,ordinal in fields]
                    if not board.complete_frame_sequence(anchors): continue
                    request('screendump',{'filename':str(out/'score.ppm')})
                    log = board.text(board.qconsole(disk,live=True))
                    if not board.hw.SCORE.search(log) and not board.score_visible(board.console_frame(out/'score.ppm')):
                        continue
                    score_at=time.monotonic()
                now=time.monotonic()
                action=board.postscore_quit(now,score_at,last_quit,1)
                if action:
                    if action=='RETRY_QUIT':
                        for _ in range(5): key('backspace')
                    for k in ('q','u','i','t','ret'): key(k)
                    time.sleep(.45)
                    key('y')
                    last_quit=time.monotonic()
                    with (out/'postscore-input.txt').open('a') as log:
                        print(action,file=log)
            else:
                request('screendump',{'filename':str(out/'last.ppm')})
                (out/'last.regs').write_text(hmp('info registers'))
                (out/'qconsole.log').write_bytes(board.qconsole(disk,live=True))
                raise ValueError('guest did not finish the demo and return to DOS before time cap')
        finally:
            if proc.poll() is None:
                request('quit')
                proc.wait(timeout=15)
    return assess(args, out)


def workload_counts(path):
    lines = path.read_text().splitlines()
    if not lines or lines[-1] != 'gates 971' or not lines[0].startswith('interval '):
        raise ValueError('original frame gates missing from workload counters')
    text_count, other_count, rep_count = map(int, lines[0].split()[1:])
    forms, mnemonics = set(), Counter()
    for line in lines[1:-1]:
        kind, escape, modrm, number, mnemonic = line.split()
        key = (int(escape,16), int(modrm,16))
        count = int(number)
        if kind != 'form' or key in forms or not (0xd8 <= key[0] <= 0xdf and 0 <= key[1] <= 255) or count <= 0:
            raise ValueError('invalid x87 form counter')
        forms.add(key)
        mnemonics[mnemonic] += count
    if not (0 < mnemonics.total() <= text_count and 0 <= rep_count <= text_count and other_count >= 0):
        raise ValueError('invalid workload instruction totals')
    return {'coff_text_callbacks':text_count,'other_callbacks':other_count,
            'rep_string_callbacks_in_text':rep_count,'x87_callbacks_in_text':mnemonics.total(),
            'x87_mnemonics':dict(mnemonics.most_common())}


def assess(args, out):
    source = args.fixture/'boot.img'
    media = json.loads((out/'fixture.json').read_text())
    fixture.verify(source,media)
    disk, wav, trace = out/'saved.img', out/'audio.wav', out/'frames.txt'
    bios, vga = args.rom_dir/'bios.bin', args.rom_dir/'vgabios-stdvga.bin'
    plugin_source = Path(__file__).with_name('quake_frame_trace.c')
    inputs = json.loads((out/'inputs.json').read_text())
    profile = 'quake_workload.c' in inputs
    if args.workload_profile and not profile:
        raise ValueError('retained run is missing the requested workload profiler')
    if inputs!=tool_inputs(args,plugin_source,out/'frames.so',profile):
        raise ValueError('reference executable, observer, or firmware differs from the launch')
    raw = board.qconsole(disk)
    (out/'qconsole.log').write_bytes(raw)
    score = board.checked_score(board.text(raw))
    events = [line.split() for line in trace.read_text().splitlines()]
    if [r[0] for r in events] != ['message']*4 + ['gate','message']*971:
        raise ValueError('original frame and message instruction sequence differs')
    gates = [r for r in events if r[0]=='gate']
    if [int(r[2]) for r in gates]!=list(range(971)):
        raise ValueError('original guest frame counter sequence differs')
    samples = wave_windows(wav,int(gates[0][1]),int(gates[-1][1]))
    if samples['loud_windows']<3 or not re.search(r':\s*0x13\b',(out/'bda.txt').read_text()):
        raise ValueError('missing real in-demo loud mixer windows or mode 13h')
    if fixture.sha(source)!=media['boot_sha256'] or (out/'debug.log').read_text().splitlines() != [' DOS',' DPMI',' EXIT']:
        raise ValueError('input disk changed or DOS markers differ')
    regs = (out/'guest.regs').read_text()
    cs = re.search(r'(?m)^CS =(\w+) 10000000 (\w+) ',regs)
    if not cs: raise ValueError('original game segment base missing from QMP')
    registers = {k.lower():v for k,v in re.findall(r'\b(CR[034])=([0-9a-fA-F]+)',regs)}
    context = board.checked_context({'cs':cs[1],**registers},media['dpmi_host'])
    context.update(cs_base='10000000',cs_limit=cs[2],iopl=(int(re.search(r'EFL=(\w+)',regs)[1],16)>>12)&3)
    artifacts = {p.name:fixture.sha(p) for p in (args.qemu,bios,vga,args.header_dir/'qemu-plugin.h',
                 plugin_source,out/'frames.so',source,out/'fixture.json',trace,out/'guest.regs',out/'bda.txt',out/'score.ppm',
                 wav,out/'qconsole.log',disk,out/'command.json')}
    result = {'classification':'QEMU host reference','hardware_acceptance':False,'fpga_fps':None,'guest':score,
            'game_context':context,'gate_count':len(gates),'message_count':len(events)-len(gates),'audio':samples,'sha256':artifacts}
    inputs_log=out/'postscore-input.txt'
    if inputs_log.exists():
        attempts=inputs_log.read_text().splitlines()
        if not attempts or attempts[0]!='QUIT' or any(s!='RETRY_QUIT' for s in attempts[1:]):
            raise ValueError('invalid post-score input attempts')
        result['postscore_input']=attempts
        result['sha256'][inputs_log.name]=fixture.sha(inputs_log)
    if profile:
        result['workload'] = workload_counts(out/'workload.txt')
        artifacts.update({p.name:fixture.sha(p) for p in (
            plugin_source.with_name('quake_workload.c'),out/'workload.so',out/'workload.txt')})
    return result


if __name__=='__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('fixture',type=Path)
    parser.add_argument('out',type=Path)
    parser.add_argument('--qemu',type=Path,required=True)
    parser.add_argument('--rom-dir',type=Path,required=True)
    parser.add_argument('--header-dir',type=Path,required=True)
    parser.add_argument('--timeout',type=float,default=240)
    parser.add_argument('--workload-profile',action='store_true',
                        help='count instructions and x87 forms between the original timedemo frame gates')
    parser.add_argument('--readback',action='store_true',help='verify the retained run and FAT/WAV output')
    args=parser.parse_args()
    result=assess(args,args.out) if args.readback else reference(args)
    (args.out/'result.json').write_text(json.dumps(result,indent=2)+'\n')
    print(json.dumps(result,indent=2))
