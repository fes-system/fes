# The EDID reader's serial wire, 50 MHz CLOCK0_50 to the scanout guard's 100 MHz.
# One registered bit held for 640 ns; the receiver samples it in the middle.
proc _edid_one {kind names what} {
    set found [$kind -nowarn $names]
    if {[get_collection_size $found] != 1} {error "DE25 EDID link changed: $what ([get_collection_size $found])"}
    return $found
}
set edid_guard {soc_inst|subsys_periph|fes_scanout_guard|fes_scanout_guard}
set edid_launch [_edid_one get_registers {fes_video_inst|g_edid.reader|serial fes_video_inst|g_edid|reader|serial} launch]
set edid_capture [_edid_one get_registers [list "$edid_guard|g_edid.store|serial_sync\[0\]" "$edid_guard|g_edid|store|serial_sync\[0\]"] capture]
_edid_one get_registers [list "$edid_guard|g_edid.store|serial_sync\[1\]" "$edid_guard|g_edid|store|serial_sync\[1\]"] "second stage"
set_false_path -from $edid_launch -to $edid_capture
