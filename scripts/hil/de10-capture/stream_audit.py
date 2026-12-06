"""Independently verify every native wire packet and every decoded video/PCM byte."""
import argparse
from collections import Counter
from fractions import Fraction
import hashlib
import json
from pathlib import Path
import struct
import subprocess
import tempfile
import time
import zlib

HEADER = struct.Struct('<4sHHQQ')
RATE = Fraction(125875,1796)
CLOCK = 61_440_000
PERIOD = CLOCK / RATE
SECOND = 1_000_000_000


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def tick(ns):
    return (ns * CLOCK + SECOND - 1) // SECOND


def hash_output(clip, stream, options):
    args = ['ffmpeg','-nostdin','-v','error','-i',str(clip),'-map',stream,*options,'pipe:1']
    with subprocess.Popen(args,stdout=subprocess.PIPE) as proc:
        sha = hashlib.sha256()
        size = 0
        while chunk := proc.stdout.read(1024*1024):
            sha.update(chunk)
            size += len(chunk)
        check(proc.wait() == 0, 'ffmpeg decode failed')
        return size,sha.hexdigest()


def audit(raw, clip, long):
    stamp = time.monotonic()
    wire_hash, pixels_hash, pcm_hash = (hashlib.sha256() for _ in range(3))
    first, last, first_seq, count = {}, {}, {}, Counter()
    sound = Counter()
    period_num, period_den = PERIOD.as_integer_ratio()
    high = 0
    silent = bytes(512)
    with raw.open('rb') as wire, tempfile.TemporaryFile(dir=clip.parent) as pcm:
        def read(n):
            b = wire.read(n)
            check(len(b) == n, 'wire truncated or missing FVE1')
            wire_hash.update(b)
            return b

        while True:
            tag,w,h,seq,ns = HEADER.unpack(read(24))
            if tag == b'FVE1':
                check((w,h,seq,ns) == (0,0,count[b'FVC2'],count[b'FAC1']) and not wire.read(1),
                      'wrong completion counts or trailing bytes')
                break
            check(tag in (b'FVC2', b'FAC1'), 'unexpected packet type')
            if tag not in first:
                first[tag],first_seq[tag] = ns,seq
            check(seq==first_seq[tag]+count[tag], f'{tag!r} sequence gap at {seq}')
            elapsed = tick(ns)-tick(first[tag])
            if tag == b'FVC2':
                check((w,h) == (320,400),'unexpected native dimensions')
                phase = abs(elapsed*period_den-count[tag]*period_num)
                check(phase < period_den, f'video cadence loss at {seq}')
                high = max(high,phase)
                crc, = struct.unpack('<I',read(4))
                frame = read(320*400*4)
                check(crc==zlib.crc32(frame), f'wrong FPGA CRC32 at {seq}')
                pixels_hash.update(frame)
            else:
                check((w,h)==(256,0) and elapsed==327680*count[tag], f'PCM format/cadence error at {seq}')
                data = read(512)
                pcm.write(data)
                if data != silent:
                    sound[(ns-first[tag])//(300*SECOND)] += 1
            count[tag] += 1
            last[tag] = ns
            if tag==b'FVC2' and count[tag]%16800==0:
                print(f'{count[tag]} source frames checked in {time.monotonic()-stamp:.1f}s', flush=True)
        v,a = b'FVC2',b'FAC1'
        check(count[v] > 150 and count[a] > 375,'capture too short')
        duration = Fraction(count[v],1)/RATE
        if long:
            check(Fraction(3599,2)<=duration<=1802,'30-minute continuous capture missing')
        samples = int(Fraction(count[v]*48000,1)/RATE+Fraction(1,2))
        offset = ((first[a]-first[v])*48000+SECOND//2)//SECOND
        pad_before,skip = max(0,offset),max(0,-offset)
        using = min(samples-pad_before,count[a]*256-skip)
        pad_after = samples-using-pad_before
        check(using > 96000 and 0<=pad_after<=941 and pad_before<=941, 'PCM clips exceed source boundary tolerance')
        pcm_hash.update(bytes(pad_before*2))
        pcm.seek(skip*2)
        remaining = using*2
        audible = False
        while remaining:
            chunk = pcm.read(min(1<<20,remaining))
            check(chunk,'truncated local PCM spool')
            audible = audible or any(chunk)
            pcm_hash.update(chunk)
            remaining -= len(chunk)
        check(audible,'no nonzero PCM in the aligned gameplay audio')
        pcm_hash.update(bytes(pad_after*2))
    probe = json.loads(subprocess.check_output(['ffprobe','-v','error','-show_streams','-of','json',str(clip)]))['streams']
    check(len(probe)==2,'exactly one video and one audio stream required')
    video,audio = probe
    check((video['codec_name'],video['width'],video['height'],video['pix_fmt'],video['display_aspect_ratio'])==
          ('ffv1',320,400,'bgr0','4:3') and (audio['codec_name'],audio['sample_rate'],audio['channels'])==
          ('pcm_s16le','48000',1),'unexpected MKV codecs or geometry')
    # Matroska uses a 1 ms time base. Compare every stored playback timestamp to the
    # FPGA-derived rational cadence, and every PCM packet to its first sample.
    counts=[0,0]
    max_delta=[Fraction(0),Fraction(0)]
    bases=[Fraction(video['time_base']),Fraction(audio['time_base'])]
    with subprocess.Popen(['ffprobe','-v','error','-show_entries','packet=stream_index,pts,size',
                           '-of','csv=p=0',str(clip)],stdout=subprocess.PIPE,text=True) as probe_pts:
        for line in probe_pts.stdout:
            index,pts,nbytes=map(int,line.strip().split(','))
            target = counts[0]/RATE if index==0 else Fraction(counts[1],48000)
            delta=abs(pts*bases[index]-target)
            check(delta<=bases[index], f'playback timestamp outside mux tick on stream {index}: {pts}')
            max_delta[index]=max(max_delta[index],delta)
            check(index==0 or nbytes%2==0,'partial stored PCM sample')
            counts[index]+=1 if index==0 else nbytes//2
        check(probe_pts.wait()==0 and counts==[count[v],samples],'unexpected Matroska packet/sample counts')
    frames = hash_output(clip,'0:v:0',['-pix_fmt','bgr0','-fps_mode','passthrough','-f','rawvideo'])
    check(frames == (count[v]*320*400*4,pixels_hash.hexdigest()),'decoded FFV1 does not match source pixels')
    decoded = hash_output(clip,'0:a:0',['-c:a','pcm_s16le','-f','s16le'])
    check(decoded == (samples*2,pcm_hash.hexdigest()),'decoded PCM does not match aligned native samples')
    with clip.open('rb') as f:
        clip_hash = hashlib.file_digest(f,'sha256').hexdigest()
    return dict(source_frames=count[v], matched_video_frames=count[v], source_pcm_blocks=count[a], matched_pcm_samples=samples,
                max_mux_pts_error_ms=[float(x*1000) for x in max_delta],source_samples_used=using,leading_silence_samples=pad_before,trailing_silence_samples=pad_after,
                sound_blocks_by_five_minutes={i:sound[i] for i in range((int(duration)//300)+1)},nonzero_aligned_pcm=audible, duration_seconds=float(duration), sequence_gaps=0,
                video_crc_errors=0, max_video_phase_ticks=str(Fraction(high,period_den)),pcm_tick_errors=0,
                first_video_sequence=first_seq[v],last_video_sequence=first_seq[v]+count[v]-1,
                first_audio_sequence=first_seq[a],last_audio_sequence=first_seq[a]+count[a]-1,
                wire_bytes=raw.stat().st_size,wire_sha256=wire_hash.hexdigest(),video_sha256=frames[1],
                aligned_audio_sha256=decoded[1],mkv_bytes=clip.stat().st_size,mkv_sha256=clip_hash)


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('session',type=Path)
    p.add_argument('--case',choices=['first','retry'],required=True)
    p.add_argument('--fixture',action='store_true',help='short offline archived first clip')
    a = p.parse_args()
    publication=a.session/(a.case+'-publication.json')
    if publication.exists():
        receipt=json.loads(publication.read_bytes())
        check(receipt['capture_id']==(a.session/(a.case+'-id')).read_text().strip(),'capture ID differs from managed Start')
    else:
        result=json.loads((a.session/'result.json').read_bytes())
        receipt=result['goals'][a.case]['receipt']
    check(receipt['state']=='complete' and receipt['filename']==f"pc386-{receipt['capture_id']}.mkv",
          'complete managed receipt missing')
    verdict = audit(a.session/(a.case+'-wire.raw'),a.session/'recordings'/receipt['filename'],
                    a.case=='first' and not a.fixture)
    print(json.dumps(verdict, sort_keys=True),flush=True)
