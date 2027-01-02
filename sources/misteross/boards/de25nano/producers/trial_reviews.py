"""Review a compile-only DE25 port fit, for scripts/powerboat/org_trial_runner.py.

A compile-only build leaves out the two fitted reviews that package export
runs. This collects both from the trial's fit. It runs quartus_sta, so it lives
beside the producers: build_menu_package brings in scripts.quartus_tools, whose
hook refuses Quartus in a process that holds no lease.
"""
from boards.de25nano.producers import build_menu_package as common
from boards.de25nano.scanout import async_inputs, audio_reference


def timing_evidence(directory, quartus_root, vendor_archive, *, builder):
    paths, _ = common.authenticate_tools(builder, quartus_root)
    sta = paths['quartus'].with_name('quartus_sta')
    async_review = async_inputs.collect(directory, sta, vendor_archive=vendor_archive)
    audio_review = audio_reference.collect(directory, sta, vendor_archive)
    return common.timing_evidence(directory, async_review=async_review, audio_review=audio_review)
