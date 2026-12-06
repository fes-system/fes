# Each peer reset enters one data synchronizer stage. Local reset release and
# every subsequent stage and functional load keep their normal timing checks.
foreach {source head} {
    {dreamcast_guest|fabric_reset|sync_regs[1]} {soc_inst|subsys_periph|gdrom_periph_reset_sync|release_pipe[0]|d}
    {soc_inst|subsys_periph|rst_controller|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out} {soc_inst|subsys_periph|gdrom_holly_reset_sync|release_pipe[0]|d}
} {
    set gdrom_reset_peer [get_registers $source]
    set gdrom_reset_head [get_pins -compatibility_mode -nocase -nowarn $head]
    if {[get_collection_size $gdrom_reset_peer] != 1 || [get_collection_size $gdrom_reset_head] != 1} {
        error "Dreamcast GD-ROM peer reset ingress changed"
    }
    set_false_path -from $gdrom_reset_peer -to $gdrom_reset_head
}
