# Only token/level synchronizer heads cross between the two clock domains.
# Line pixels cross the dual-clock M20K port with a complete-bank ownership
# handshake. The second stage of each token stays timed in its capture clock.
proc dreamcast_video_token {source destination} {
    set launch [get_registers -nowarn "dreamcast_guest|scanout|$source"]
    set head [get_pins -compatibility_mode -nocase -nowarn "dreamcast_guest|scanout|${destination}|d"]
    if {[get_collection_size $launch] != 1 || [get_collection_size $head] != 1} {
        error "Unexpected Dreamcast scanout token path $source to $destination"
    }
    set_false_path -from $launch -to $head
}
dreamcast_video_token frame_request {memory_frame_sync[0]}
dreamcast_video_token {line_request[0]} {memory_line_sync0[0]}
dreamcast_video_token {line_request[1]} {memory_line_sync1[0]}
dreamcast_video_token frame_ack {pixel_frame_sync[0]}
dreamcast_video_token frame_available {pixel_available_sync[0]}
dreamcast_video_token frame_repeat {pixel_repeat_sync[0]}
dreamcast_video_token frame_rgb24 {pixel_rgb24_sync[0]}
dreamcast_video_token frame_rgb32 {pixel_rgb32_sync[0]}
dreamcast_video_token {line_ack[0]} {pixel_line_sync0[0]}
dreamcast_video_token {line_ack[1]} {pixel_line_sync1[0]}
