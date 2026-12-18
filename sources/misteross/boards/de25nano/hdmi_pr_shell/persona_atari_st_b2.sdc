# Stage B2 Atari 520ST PR persona 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}
set adapter_bundle_max_ns 9.500

# Two-flop synchronizers crossing clk (100 MHz) <-> pixel_clk (74.25 MHz) inside st_video_adapter.
foreach {label source head second} {
    video_hold     {video_hold}                        {video_adapter|hold_meta}         {video_adapter|hold_sync}
    config_request {video_adapter|config_request}      {video_adapter|config_req_meta}   {video_adapter|config_req_sync}
    config_ack     {video_adapter|config_ack}          {video_adapter|config_ack_meta}   {video_adapter|config_ack_sync}
    job_request0   {video_adapter|job_request[0]}      {video_adapter|job_req_meta[0]}   {video_adapter|job_req_sync[0]}
    job_request1   {video_adapter|job_request[1]}      {video_adapter|job_req_meta[1]}   {video_adapter|job_req_sync[1]}
    job_done0      {video_adapter|job_done[0]}         {video_adapter|job_done_meta[0]}  {video_adapter|job_done_sync[0]}
    job_done1      {video_adapter|job_done[1]}         {video_adapter|job_done_meta[1]}  {video_adapter|job_done_sync[1]}
} {
    set launches [get_registers -nowarn [list "${base}|${source}" "${base}|${source}~DUPLICATE"]]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] < 1 || [get_collection_size $launches] > 2 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 Atari ST $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Held metadata bundles guarded by the request/ack and job_request/job_done toggles.
foreach {label sources sinks} {
    config_bundle
        {video_adapter|config_bundle_sys[*]}
        {video_adapter|pending_config[*] video_adapter|active_base[*] video_adapter|active_resolution[*] video_adapter|active_palette[*]}
    job_params
        {video_adapter|job_high[*] video_adapter|job_start[0][*] video_adapter|job_start[1][*] video_adapter|job_start_ok[*]}
        {video_adapter|memory_words[*] video_adapter|legacy_addr[*] video_adapter|legacy_req video_adapter|memory_state* video_adapter|job_ok[*] video_adapter|job_done[*]}
    job_status
        {video_adapter|job_ok[*]}
        {video_adapter|cache_valid[*]}
} {
    set src_patterns {}
    foreach pat $sources { lappend src_patterns "${base}|${pat}" }
    set dst_patterns {}
    foreach pat $sinks { lappend dst_patterns "${base}|${pat}" }
    set launches [get_registers -nowarn $src_patterns]
    set captures [get_registers -nowarn $dst_patterns]
    if {[get_collection_size $launches] == 0 || [get_collection_size $captures] == 0} {
        error "Stage B2 Atari ST held $label bundle endpoints changed"
    }
    set_net_delay  -max $adapter_bundle_max_ns -from $launches -to $captures
    set_data_delay      $adapter_bundle_max_ns -from $launches -to $captures
    set_max_skew        $adapter_bundle_max_ns -from $launches -to $captures
    set_max_delay       $adapter_bundle_max_ns -from $launches -to $captures
    set_min_delay  0.000                       -from $launches -to $captures
}
