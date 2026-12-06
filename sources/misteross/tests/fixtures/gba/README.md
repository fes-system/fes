# Game Boy Advance diagnostic cartridge

Build with ARM GNU binutils from this directory.

```sh
arm-none-eabi-as -mcpu=arm7tdmi -o diagnostic.o diagnostic.S
arm-none-eabi-ld -Ttext 0x08000000 --entry 0x08000000 -o diagnostic.elf diagnostic.o
arm-none-eabi-objcopy -O binary -j .text --gap-fill 0 --pad-to 0x08008000 diagnostic.elf diagnostic.gba
```

The ROM starts at the cartridge entry point using the stock MiSTer core's
built-in BIOS. It displays three RGB bars and a row of ten gamepad indicators
ordered A, B, Select, Start, Right, Left, Up, Down, R, L. PSG channel 2
plays a 440 Hz tone on both speakers.
