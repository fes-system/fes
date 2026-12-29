"""Prepare the opt-in DE25 Dreamcast stereo audio sources."""

from hashlib import sha256
import re
import shutil
import xml.etree.ElementTree as ET


POLICY = "aica-dry-i2s-stereo-v1"
CDC_CONSTRAINTS = "aica-audio-cdc.sdc"
MODULE = "fes_dreamcast_audio"
RTL = (MODULE + ".sv", "fes_dreamcast_audio_rate.sv", "fes_audio_i2s.v")
PINS = {"HDMI_MCLK": "CF1", "HDMI_SCLK": "BW1", "HDMI_LRCLK": "BR6", "HDMI_I2S": "CB2"}
STATUS = ("pcm_overrun", "rate_underflow", "rate_overflow")
PCM = {"pcm_reset": ("output", ""), "pcm_valid": ("output", ""), "pcm_overrun": ("output", ""),
       "pcm_left": ("output", "[15:0]"), "pcm_right": ("output", "[15:0]")}
HDMI_CONFIG = "fes_de25_scanout_hdmi_config.v"
# The 12.288 MHz audio clock that ../ip/ip_files.tcl makes, as canonical XML:
# Quartus sometimes swaps the file's two namespace declarations.
PLL_SHA256 = "08b685f472b01669f845eb52db61848880419630fd0317ae1aa2b5855e9f6444"


def pll_digest(path):
    try:
        return sha256(ET.canonicalize(from_file=path).encode()).hexdigest()
    except ET.ParseError:
        return None


def check_pll(path, display):
    """The made audio PLL is the reviewed one."""
    if path.is_symlink() or not path.is_file():
        raise ValueError("missing or linked audio PLL")
    parameters = display.pll_parameters(path.read_bytes())
    expected = {"gui_reference_clock_frequency": "50.0", "gui_number_of_clocks": "1",
                "gui_output_clock_frequency0": "12.288", "gui_use_locked": "true", "gui_use_coreclk": "false",
                "gui_phase_shift0": "0.0", "gui_duty_cycle0": "50.0",
                "system_info_device_component": "A5EB013BB23BE4SCS"}
    if any(parameters.get(key) != value for key, value in expected.items()):
        raise ValueError("audio PLL contract changed")
    if pll_digest(path) != PLL_SHA256:
        raise ValueError("audio PLL differs from its reviewed settings")


def stage(directory, here, shared_rtl):
    for name in RTL:
        shutil.copyfile((shared_rtl if name == "fes_audio_i2s.v" else here) / name, directory / name)


def check_pins(qsf):
    for port, pin in PINS.items():
        if re.findall(rf"^set_location_assignment (\S+)[ \t]+-to {port}[ \t]*$", qsf, re.M) != ["PIN_" + pin]:
            raise ValueError(f"DE25 audio pin assignment changed: {port}")
        if re.findall(rf'^set_instance_assignment -name IO_STANDARD (.*?)[ \t]+-to {port}[ \t]*$',
                      qsf, re.M) != ['"3.3-V LVCMOS"']:
            raise ValueError(f"DE25 audio I/O standard changed: {port}")


def stereo_config(original):
    """Use I2S0 only, HDMI two-channel count, and stereo channel allocation."""
    candidate = original
    # ADV7513 Rev. B sections 4.4.1.1 and 4.4.3–4.4.4. Leave the existing
    # word length, sampling, video, and I2C controller sequencing untouched.
    for index, before, after in ((6, b"0cbc", b"0c84"), (16, b"7307", b"7301"), (17, b"761f", b"7600")):
        row = rb"(?m)^([ \t]*6'd" + str(index).encode() + rb":[ \t]*setting = 16'h)" + before + rb";[^\r\n]*"
        candidate, count = re.subn(row, rb"\g<1>" + after + b"; // Two-channel audio", candidate)
        if count != 1:
            raise ValueError(f"HDMI transmitter I2S table row changed: {index}")
    return candidate


def configure_transmitter(project, receipt):
    config = project / "fes_mailbox" / HDMI_CONFIG
    original = config.read_bytes()
    recorded = receipt["scanout"]["hdmi_inputs"]
    if recorded["config_sha256"] != sha256(original).hexdigest():
        raise ValueError("DE25 transmitter table differs from the recorded scanout source")
    derived = stereo_config(original)
    result = {"policy": POLICY, "original_config_sha256": recorded["config_sha256"],
              "stereo_config_sha256": sha256(derived).hexdigest(), "pins": PINS}
    config.write_bytes(derived)
    recorded["config_sha256"] = result["stereo_config_sha256"]
    return result
