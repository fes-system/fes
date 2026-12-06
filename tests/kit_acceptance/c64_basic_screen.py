"""Recognize C64 BASIC in the native viewport shared by VICE and kit HDMI."""
import numpy as np

BANNER = '**** COMMODORE 64 BASIC V2 ****'


class BasicScreen:
    def __init__(self, chargen):
        # The first 2 KiB contain the uppercase screen-code glyphs.
        self.glyphs = np.unpackbits(np.frombuffer(chargen[:2048], dtype=np.uint8)).reshape(256, 8, 8)

    @classmethod
    def from_firmware(cls, firmware):
        # The kit firmware blob starts with the 8 KiB BASIC and KERNAL ROMs.
        return cls(firmware.read_bytes()[16384:])

    def line(self, red, x, y, text):
        cells = red[y:y + 8, x:x + len(text) * 8].reshape(8, len(text), 8).transpose(1, 0, 2)
        expected = self.glyphs[[ord(c) & 63 for c in text]]
        # The capture separates the foreground and background at this level
        # on both calibrated devices, including chroma fringes.
        return np.array_equal(cells > 75, expected)

    def boot_text(self, red):
        return self.line(red, 64, 43, BANNER) and self.line(red, 32, 75, 'READY.')

    def ready(self, red):
        # Allow the blinking cursor at column one on the empty command line.
        return self.boot_text(red) and self.line(red, 40, 83, ' ' * 39)
