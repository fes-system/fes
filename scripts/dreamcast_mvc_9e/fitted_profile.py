"""Private diagnostic input contract, no package authorization."""
from grids import *
from boards.de25nano.scanout import vendor_reference
from boards.de25nano.dreamcast import holly_city
def profile():
    assert sha(B/'fit-report.json')=='fc3e01afe06dfe1d2f03a91dcca5def3bca2b364ee28da5e36f1379f2abc6db0'
    assert verify_record_source_at_revision(M,(native/'build-inputs.json').read_bytes())==record
    assert s.record_wet_profile(record,diagnostic_minimal=True)
    assert s.record_hps_only_loader(record)
    managed.verify_wet_wip_inputs(P,record)
    managed.verify_gdrom_route(P,managed.dreamcast.load(D.parent/'hps/build.py','de25_hps_tools'),minimal_scanout=True)
    sources=s.reviewed_sources(True,True,True,native_aica=True,aica_sdram=True,aica_audio=True,wet=True,city_renderer=True)
    expected=s.combined_area_sources(P,sources)
    wrapper='dreamcast/'+holly_city.SYSTEM_RTL
    assert expected[wrapper]==holly_city.HPS_ONLY_SYSTEM_SHA256
    assert all(record['source_inputs'][path]==h for path,h in holly_city.MVC2_POLYGON_READ_SOURCES.items())
    expected[wrapper]=holly_city.MVC2_SYSTEM_VARIANTS[1][1]
    for name,h in expected.items():s.verify_reviewed_source(P,name,h)
    s.verify_audio_sources(P,record['source_inputs'],wet_parameters=record['parameters'])
    for item in ('fes_de25_min_scanout.v','generated/fes_de25_scanout.vh'):
        assert sha(P/'fes_mailbox'/item)==record['source_inputs']['boards/de25nano/scanout/'+item]
    # The historical fit binds the staged SDC to its original committed inputs.
    clock_source = 'boards/de25nano/scanout/clocks_min.sdc'
    assert sha(P/'fes_mailbox/clocks.sdc')==record['source_inputs'][clock_source]
    assert s.report_rows(reports('proof','common'),'bank-b-ready.tsv',2)==[[s.CAL_META,s.CAL_READY]]
    async_inputs.input_findings(q)
    resets=s.reset_rows(q,True,wet=True,hps_only=True)
    assert resets
    output_reset.findings(q,split_first_lock=True,dreamcast_reset_rows=resets)
    vendor_reference.output_findings(q,timed_video=True,dreamcast_stereo=True)
    print('Bound diagnostic wrapper, inputs, reset domains, HDMI and GD-ROM',len(expected))
def receipt(number, name):
    if name in ('reset','crossings'):
        name='reset-clears' if name=='reset' else name
        return reports('proof4',name)
    return reports("proof", name)
