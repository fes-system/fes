"""Private per-rule traceability. The export path does not consume this format."""
from fitted_profile import *
evidence={
'TMC-20011':'HDMI asynchronous input and ingress exceptions',
'TMC-20012':'board output and video pin checks',
'RDC-50003':'sidecar, shell and output reset domains',
'TMC-20021':'Bank B minimum-only delay provenance',
'TMC-20025':'overridden pixel cuts and effective generated exception',
'RES-50010':'calibration membership, constant crop, physical reset census',
'CDC-50002':'audio handshake topology, endpoints and LUT equations',
'CDC-50102':'audio lanes, crop and held fault payload data and net delay',
'CDC-50008':'two Gray pointers, exact bit joins, delay, skew and local transition properties',
'LNT-30023':'POST synchronous clear pins, polarity and four-corner paths',
'LNT-30010':'raster context clear and enable census',
'FLP-40006':'mixer lane transfers, register inventory and retimed aliases',
'FLP-10000':'M20K ownership, reservations and RAM inventory delta',
'TMC-20602':'exact register census, directional and paired timing, release and arbitration checks'}
def ledger(report,counts):
    assert set(counts)==set(evidence)
    result={}
    for rule in sorted(counts):
        names,data=mf.table(report,rule)
        assert len(data)==counts[rule] and all(not row[-1] for row in data)
        result[rule]=dict(rows=len(data),review=evidence[rule],
            table_sha256=hashlib.sha256(json.dumps([names,*data],separators=(',',':')).encode()).hexdigest())
    return result
def identity(source,report,artifact):
    assert source['revision']==report['revision']=='9e9bf5c858e6512dee2f00d29323528ff13e5594'
    assert report['build_record']==sha(native/'build-inputs.json')
    assert report['payload']==sha(artifact)=='1b3d13789c047b78d6015b39bc7b9265f150bbd565b710334db5dad3c5b60a8a'
    assert report['package_timing_admission'] is False
