"""The P5 executable board's performance and bring-up clock configurations."""
from contextlib import contextmanager
from fractions import Fraction
import hashlib
import re
from unittest.mock import patch

DEFAULT_PROFILE = 'bringup'
MODEL = '486dx'  # The AT integration and its guest-rate generator.
# The DE25 AT PLL and generated Qsys reset parent qualified together at C0=51.
# The audio output uses the same VCO / 255 as the performance profile.
BRINGUP = {'c0': 51, 'pll_ip': 'machine_pll_bringup.ip',
           'pll_ip_sha256': 'd7fde9016686e6486b102dbc252c49f99397dff5f322fbae0abe04eefe02f5ba',
           'parent_sha256': '10defc9a021d7119aac2bbc793ac0d6913e902b99f85cb29977c452996eeb249'}
# The first clock rung above bring-up: C0=46, 68.115942 MHz. Pro 26.3 kept
# M=188, N=3 and audio C1=255, and generated the bring-up parent's window body
# and ten reset children under a new interconnect name.
C46 = {'c0': 46, 'pll_ip': 'machine_pll_c46.ip',
       'pll_ip_sha256': '75c334999708c91a74fa17b30853eefae40c30766445234d89bb83b37e4ed417',
       'parent_sha256': 'd4f7ce0a9cf908ba0a4b7b0810dae13243d7444e75f042ca250c119671f6067a'}
# Lower rungs, C0=47 (66.666667 MHz) and C0=48 (65.277778 MHz). Pro 26.3 kept
# M=188, N=3 and audio C1=255 for each, and generated the same reviewed parent
# under a new interconnect name.
C47 = {'c0': 47, 'pll_ip': 'machine_pll_c47.ip',
       'pll_ip_sha256': '39f80d8a33d6a7bdacccbe99d95b0c8d039446b728c7432189c9cb294fe6a61e',
       'parent_sha256': '11125a965d2c7060c7a006809d17cf583c3263d29fd898edc8d9cf1ec3179ece'}
C48 = {'c0': 48, 'pll_ip': 'machine_pll_c48.ip',
       'pll_ip_sha256': 'f2397073df9ddb22712ef6a88f8eb84a21eaf55dd4123198dc09b511245813fa',
       'parent_sha256': 'f6018116c9de74b5f7ed360555e6e5cfe1404a7ad5ef4d90903dd1bc8c151d22'}
# Keep the audio master and VCO fixed. C0=31 is the slowest integer
# divider at or above 100 MHz (101.075269 MHz versus 97.916667 at C0=32).
TARGET100 = {'c0': 31, 'pll_ip': 'machine_pll_target100.ip',
             'pll_ip_sha256': '341f552fd30551d11a20c8efaaae98e7685b958f51fcfd4dadaa21bb5ac5a5cc',
             # Pro 26.3 generated the same reviewed window body and ten
             # reset children as the bring-up parent.
             'parent_sha256': '81ef19943a769fe18f6f13271d265dcd92bc96344eb9ea1b5c112dd648fd9328'}
PRIVATE_PROFILES = {'bringup': BRINGUP, 'c46': C46, 'c47': C47, 'c48': C48, 'target100': TARGET100}
# The fes.pcp5 package's clock profile.
PACKAGE_PROFILE = 'c47'
# The fes.pcp5 package's model and its clock, as scanout/audio_reference.py
# reads a per-model machine's PLL pins (pc386/model_clocks.py's form).
MODEL_CLOCKS = {'pcp5': PRIVATE_PROFILES[PACKAGE_PROFILE]}
PROFILES = ('performance', *PRIVATE_PROFILES)
HIGH_CLOCK_DEFINE = 'PCP5_HIGH_CLOCK'
# pc386/model_clocks.py's VCO, 50 MHz x 188 / 3, in Hz.
VCO_HZ = Fraction(50_000_000 * 188, 3)
# pc386-clocks.sdc caps every held machine bundle at min(10 ns, period - 1 ps).
HELD_BUNDLE_CAP_NS = 10


def period_ns(name):
    return PRIVATE_PROFILES[name]['c0'] * 1_000_000_000 / VCO_HZ


def rtl_define(name):
    """The bring-up RTL closes only at C0=51; any faster private clock needs the high-clock RTL."""
    profile = PRIVATE_PROFILES.get(name)
    return HIGH_CLOCK_DEFINE if profile and profile['c0'] < BRINGUP['c0'] else None


def video_mailboxes(name):
    """Put the video-to-machine crossings in hard-RAM mailboxes for every high-clock profile.

    Below a 10 ns period the held bundles tighten with the clock. Above
    bring-up, the high-clock fits also left the fabric crossings' hold
    unfixed (skew over the fitter's 3 ns hold-fix limit)."""
    return rtl_define(name) is not None or (name in PRIVATE_PROFILES and period_ns(name) < HELD_BUNDLE_CAP_NS)


@contextmanager
def select(pc, name):
    if name == 'performance':
        yield pc.model_clock(MODEL)
        return
    if name not in PRIVATE_PROFILES:
        raise ValueError(f'unknown P5 clock profile: {name}')
    profile = PRIVATE_PROFILES[name]
    # Use the production clock calculation for PLL outputs, audio and guest
    # timing. This private diagnostic has its own versioned machine PLL IP.
    with patch.dict(pc.CLOCKS.MODEL_CLOCKS, {MODEL: profile}):
        clock = pc.model_clock(MODEL)
    clock['pll_ip'] = pc.BOARD + 'pcp5/' + profile['pll_ip']
    if clock['clock'] < 2 * pc.sealer.GUEST_RATES['DOT1']:
        raise ValueError(f'P5 {name} clock cannot service both VGA dot phases')

    def model_clock(model=None):
        if model not in (None, MODEL):
            raise ValueError(f'P5 {name} clock requested for {model}')
        return clock
    with patch.object(pc, 'model_clock', model_clock), patch.dict(pc.MODELS, {MODEL: rtl_define(name) or pc.MODELS[MODEL]}):
        yield clock


# The 61 MHz a62a995bbc and 97ab105c89 projects produced this identical
# window interconnect. A clock change may change its generated name only.
REFERENCE_WINDOW = b'peripheral_subsys_altera_mm_interconnect_1920_xi5gepi'
REFERENCE_WINDOW_SHA256 = '3da38be8b37826615cc7484a2ede5429f6181aafac7d390383997e37dfe3dda5'
WINDOW_FOLDER = 'peripheral_subsys/peripheral_subsys/altera_mm_interconnect_1920/synth'


def review_generated_parent(project, resets):
    """Observe a new raw pin without updating or bypassing the reset gate."""
    def sha(data):
        return hashlib.sha256(data).hexdigest()

    raw = (project / resets.PARENT).read_bytes()
    tags = re.findall(rb'(?m)^[ \t]*(peripheral_subsys_altera_mm_interconnect_1920_[a-z0-9]{7})'
                      rb'[ \t]+mm_interconnect_4[ \t]*\(', raw)
    if len(tags) != 1 or raw.count(tags[0]) != 1:
        raise ValueError('expected one uniquely named window interconnect in the Qsys parent')
    name = tags[0]
    if sha(raw.replace(name, REFERENCE_WINDOW)) != BRINGUP['parent_sha256']:
        raise ValueError('Qsys parent differs from 61 MHz beyond the window interconnect name')
    window = (project / WINDOW_FOLDER / (name.decode() + '.v')).read_bytes()
    if sha(window.replace(name, REFERENCE_WINDOW)) != REFERENCE_WINDOW_SHA256:
        raise ValueError('Qsys window interconnect differs from 61 MHz beyond its name')
    for path, digest in resets.ORIGINAL_SHA256.items():
        if path != resets.PARENT and sha((project / path).read_bytes()) != digest:
            raise ValueError(f'generated reset input differs from its reviewed bytes: {path}')
    return {'parent_sha256': sha(raw), 'window_module': name.decode(), 'window_sha256': sha(window),
            'reference_parent_sha256': BRINGUP['parent_sha256'],
            'reference_window_sha256': REFERENCE_WINDOW_SHA256,
            'unchanged_reset_files': len(resets.ORIGINAL_SHA256) - 1}
