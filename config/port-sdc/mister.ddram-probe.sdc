# The shell's DDRAM probe fixture (sources/misteross/boards/de25nano/
# mister_shell/sim/ddram_probe), built as mister.ddram-probe. Its verdict
# crosses from its clock into CLK_50M (for the UART line) and into the
# picture's clock, each one bit into the first register of a two-register
# synchroniser. Upstream cuts CLK_50M from a core's clocks as a clock group;
# here each synchroniser's first register is named, and the count of each is
# exact. The numbers the UART line prints are held: the probe stops changing
# them when its result is out, before the verdict's synchroniser rises, and
# CLK_50M copies them only until it has seen the verdict. They are a bounded
# bundle, as the shell's held words are.
foreach {name count} {
    good_50[0] 1
    bad_50[0] 1
    vgd_sync[0] 1
    vbd_sync[0] 1
} {
    set first [get_registers -nowarn "${base}|emu|${name}"]
    if {[get_collection_size $first] != $count} {error "mister.ddram-probe synchroniser $name changed"}
    set_false_path -to $first
}
set launches [get_registers -nowarn "${base}|emu|numbers[*]"]
set captures [get_registers -nowarn "${base}|emu|numbers_50[*]"]
if {[get_collection_size $launches] < 64 || [get_collection_size $launches] > 96 ||
    [get_collection_size $captures] < 64 || [get_collection_size $captures] > 96} {
    error "mister.ddram-probe held numbers changed"
}
set_net_delay -max 10.000 -from $launches -to $captures
set_data_delay 10.000 -from $launches -to $captures
set_max_skew 10.000 -from $launches -to $captures
set_max_delay 10.000 -from $launches -to $captures
set_min_delay 0.000 -from $launches -to $captures
