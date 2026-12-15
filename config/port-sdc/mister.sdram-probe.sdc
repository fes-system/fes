# The shell's SDRAM probe fixture (sources/misteross/boards/de25nano/
# mister_shell/sim/sdram_probe), built as mister.sdram-probe. Its rate count
# and its retune request cross between its clock and CLK_50M, as do five
# state bits it shows, each one bit into the first register of a two- or
# three-register synchroniser. Upstream
# cuts CLK_50M from a core's clocks as a clock group; here each synchroniser's
# first register is named, and the count of each is exact.
foreach {name count} {
    passed_sync[0] 1
    retuned_sync[0] 1
    gate_sync[0] 1
    locked_50[0] 1
    vlk_sync[0] 1
    vcb_sync[0] 1
    vs0_sync[0] 1
    vs1_sync[0] 1
    vs2_sync[0] 1
    vdn_sync[0] 1
    vbd_sync[0] 1
} {
    set first [get_registers -nowarn "${base}|emu|${name}"]
    if {[get_collection_size $first] != $count} {error "mister.sdram-probe synchroniser $name changed"}
    set_false_path -to $first
}
