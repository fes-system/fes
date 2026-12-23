# The shell's SDRAM capture fixture (sources/misteross/boards/de25nano/
# mister_shell/sim/sdram_capture), built as mister.sdram-capture. The PLL's
# locked enters the scan's clock for its reset, the scan's verdict crosses to
# CLK_50M for the UART line, and locked, a beat, three bits of the scan count
# and the verdict cross into the picture's clock: each one bit into the first
# register of a two- or three-register synchroniser. Upstream cuts CLK_50M
# from a core's clocks as a clock group; here each synchroniser's first
# register is named, and the count of each is exact. The SDRAM read is not
# here: the shell times it from fes/sdram.toml.
foreach {name count} {
    reset_sync[0] 1
    good_50[0] 1
    bad_50[0] 1
    vlk_sync[0] 1
    vcb_sync[0] 1
    vs0_sync[0] 1
    vs1_sync[0] 1
    vs2_sync[0] 1
    vgd_sync[0] 1
    vbd_sync[0] 1
} {
    set first [get_registers -nowarn "${base}|emu|${name}"]
    if {[get_collection_size $first] != $count} {error "mister.sdram-capture synchroniser $name changed"}
    set_false_path -to $first
}
