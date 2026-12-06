"""Correlate the three product diagnostic records using the normal CLI capture IDs."""
from pathlib import Path
import json
import sys

from private_host import SPOOL_FIELDS

STALL_MESSAGES = {'video_queue_overflow':'target video sender queue overflowed',
                  'audio_queue_overflow':'target audio sender queue overflowed',
                  'transport_timeout':'target recording sender timed out',
                  'transport_send':'target could not send the recording stream'}


def require(ok,message):
    if not ok:
        raise ValueError(message)


def profile_rows(lines,ids):
    result={}
    for line in lines:
        idx=line.find('{"profile":"pc386-capture-v1"')
        if idx<0:
            continue
        try:
            row=json.JSONDecoder().raw_decode(line[idx:])[0]
        except ValueError:
            continue
        capture=row.get('capture_id')
        if capture in ids:
            require(capture not in result,'ambiguous reader profile for this capture')
            result[capture]=row
    return result


def correlate(folder):
    session=folder/'session'
    cases=['first','stall','retry']
    ids={k:(session/(k+'-id')).read_text().strip() for k in cases}
    require(len(set(ids.values()))==3,'managed capture IDs not distinct')
    reader=profile_rows((folder/'reader-log-after.txt').read_text().splitlines(),set(ids.values()))
    host={}
    for line in (session/'private-host/recording-spool.jsonl').read_text().splitlines():
        row=json.loads(line)
        cap=row.get('capture_id')
        if cap in ids.values():
            require(cap not in host,'duplicate host spool profile')
            host[cap]=row
    require(set(reader)==set(host)==set(ids.values()),'missing correlated host or reader profile')
    result={}
    for case,cap in ids.items():
        arm,spool=reader[cap],host[cap]
        require(all(k in spool for k in (*SPOOL_FIELDS,'failure_stage')), 'incomplete host spool profile')
        require(spool['bytes_received']>=spool['bytes_written']>0 and spool['read_calls']>0 and spool['write_calls']>0,
                'empty host transport profile')
        require(arm['sent_frames']>0 and arm['sent_audio_blocks']>0,'reader did not send authenticated A/V')
        if case=='stall':
            receipt=json.loads((session/'stall-cli-receipt.json').read_text())
            reason=arm['failure_reason']
            require(reason in STALL_MESSAGES and receipt.get('error')==STALL_MESSAGES[reason] and arm['status']!=0,
                    'injected stall lacked matching bounded reader and public terminal reason')
            if reason=='video_queue_overflow':
                require(arm['queue_video_drops']>0,'video queue failure without reported drops')
            if reason=='audio_queue_overflow':
                require(arm['queue_audio_overflows']>0,'PCM queue failure without reported overflows')
        else:
            verdict=json.loads((folder/(case+'-audit.json')).read_bytes())
            require(arm['status']==0 and arm['failure_reason']=='none' and spool['failure_stage']==''
                    and arm['queue_video_drops']==arm['queue_audio_overflows']==arm['sequence_gaps']==0
                    and spool['bytes_received']==spool['bytes_written']==verdict['wire_bytes']
                    and arm['sent_frames']==arm['valid_frames']==verdict['matched_video_frames']
                    and arm['sent_audio_blocks']==verdict['source_pcm_blocks'], 'independent raw/reader/spool counts disagree')
        result[case]={'capture_id':cap,'reader':arm,'host_spool':spool}
    return result


if __name__=='__main__':
    print(json.dumps(correlate(Path(sys.argv[1])),sort_keys=True))
