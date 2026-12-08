"""Prepare the opt-in DE25 Dreamcast stereo audio sources."""

from hashlib import sha256
import re
import shutil
from zipfile import ZipFile


POLICY = "aica-dry-i2s-stereo-v1"
CDC_CONSTRAINTS = "aica-audio-cdc.sdc"
MODULE = "fes_dreamcast_audio"
RTL = (MODULE + ".sv", "fes_dreamcast_audio_rate.sv", "fes_audio_i2s.v")
PINS = {"HDMI_MCLK": "CF1", "HDMI_SCLK": "BW1", "HDMI_LRCLK": "BR6", "HDMI_I2S": "CB2"}
STATUS = ("pcm_overrun", "rate_underflow", "rate_overflow")
PCM = {"pcm_reset": ("output", ""), "pcm_valid": ("output", ""), "pcm_overrun": ("output", ""),
       "pcm_left": ("output", "[15:0]"), "pcm_right": ("output", "[15:0]")}
HDMI_CONFIG = "fes_de25_scanout_hdmi_config.v"
VENDOR_PLL = "Demonstration/FPGA/HDMI_ASx4/av_pll.ip"


def pll_bytes(archive, display):
    with ZipFile(archive) as source:
        if source.namelist().count(VENDOR_PLL) != 1:
            raise ValueError("missing or duplicate Terasic audio PLL")
        pll = source.read(VENDOR_PLL)
    parameters = display.pll_parameters(pll)
    expected = {"gui_reference_clock_frequency": "50.0", "gui_number_of_clocks": "1",
                "gui_output_clock_frequency0": "12.288", "gui_use_locked": "true", "gui_use_coreclk": "false",
                "gui_phase_shift0": "0.0", "gui_duty_cycle0": "50.0",
                "system_info_device_component": "A5EB013BB23BE4SR1"}
    if any(parameters.get(key) != value for key, value in expected.items()):
        raise ValueError("Terasic audio PLL contract changed")
    device = b"<ipxact:value>A5EB013BB23BE4SR1</ipxact:value>"
    if pll.count(device) != 2:
        raise ValueError("Terasic audio PLL retarget metadata changed")
    return pll.replace(device, b"<ipxact:value>A5EB013BB23BE4SCS</ipxact:value>")


def stage(directory, archive, display, here, shared_rtl):
    (directory / "av_pll.ip").write_bytes(pll_bytes(archive, display))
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
        row = rb"(?m)^([ \t]*0?" + str(index).encode() + rb"[ \t]*:[ \t]*LUT_DATA[ \t]*<=[ \t]*16'h)" + before + rb";[^\r\n]*"
        candidate, count = re.subn(row, rb"\g<1>" + after + b"; // Two-channel audio", candidate)
        if count != 1:
            raise ValueError(f"Terasic transmitter I2S table row changed: {index}")
    return candidate


def configure_transmitter(project, receipt):
    config = project / "fes_mailbox" / HDMI_CONFIG
    original = config.read_bytes()
    hashes = receipt["scanout"]["hdmi_inputs"]["derived_source_sha256"]
    if hashes[HDMI_CONFIG] != sha256(original).hexdigest():
        raise ValueError("DE25 transmitter table differs from the original scanout derivation")
    derived = stereo_config(original)
    result = {"policy": POLICY, "original_config_sha256": hashes[HDMI_CONFIG],
              "stereo_config_sha256": sha256(derived).hexdigest(), "pins": PINS}
    config.write_bytes(derived)
    hashes[HDMI_CONFIG] = result["stereo_config_sha256"]
    return result
