# Experimental only. The wave clocks remain related, with setup/hold timed.
# Require every bit to resolve exactly once before applying a Gray-skew limit.
proc fes_wave_service_gray_group {path source sink} {
    foreach {which register} [list from $source to $sink] {
        set endpoints [get_registers -nowarn [format {%s|%s[*]} $path $register]]
        if {[get_collection_size $endpoints] != 4} {
            error "AICA wave service Gray endpoints did not bind: $path $register"
        }
        set $which $endpoints
    }
    set_max_skew -get_skew_value_from_clock_period src_clock_period -skew_value_multiplier 0.8 -from $from -to $to
}
foreach queue {requests results} {
    foreach {src dst} {wgray wq1 rgray rq1} {
        fes_wave_service_gray_group [format {dreamcast_guest|console|wave_service|look|%s} $queue] $src $dst
    }
}
# Exception scope, exact hierarchy and physical recovery/removal remain to be
# reviewed on a fitted design. There are deliberately no new false paths here.
foreach {src dst} {wgray wq1 rgray rq1} {
    fes_wave_service_gray_group {dreamcast_guest|console|wave_service|bulk_writes} $src $dst
}
