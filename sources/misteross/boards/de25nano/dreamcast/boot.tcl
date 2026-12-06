# Source inside System Console, after linking the programmed diagnostic design.
namespace eval de25dreamcast {}

proc de25dreamcast::words {path} {
    set channel [open $path rb]
    try {set data [read $channel]} finally {close $channel}
    if {[string length $data] % 4} {error "image is not word-aligned: $path"}
    binary scan $data iu* result
    return $result
}

proc de25dreamcast::read_word {master address} {
    set result [master_read_32 $master $address 1]
    if {[llength $result] != 1} {error "short JTAG read at [format 0x%08x $address]"}
    return [expr {[lindex $result 0] & 0xffffffff}]
}

proc de25dreamcast::stage {master base words} {
    set count [llength $words]
    for {set offset 0} {$offset < $count} {incr offset 256} {
        set address [expr {$base + 4 * $offset}]
        set chunk [lrange $words $offset [expr {$offset + 255}]]
        master_write_32 $master $address $chunk
        set readback [master_read_32 $master $address [llength $chunk]]
        if {[lmap value $readback {expr {$value & 0xffffffff}}] ne $chunk} {
            error "firmware readback mismatch at [format 0x%08x $address]"
        }
    }
}

proc de25dreamcast::await_word {master address expected timeout_ms} {
    set deadline [expr {[clock milliseconds] + $timeout_ms}]
    while {1} {
        set status [read_word $master 4]
        if {$status & 4} {error "LPDDR4 transaction fault"}
        set actual [read_word $master $address]
        if {$actual == $expected} {return}
        if {[clock milliseconds] >= $deadline} {
            error [format "timeout at 0x%08x: got 0x%08x, expected 0x%08x" $address $actual $expected]
        }
        after 25
    }
}

# Clear while the loader holds the CPU in reset. Do not reset or reconfigure
# the board after this call, as DDR initialization need not preserve data.
proc de25dreamcast::clear_work_ram {master {timeout_ms 15000}} {
    set ready 1
    if {[read_word $master 4] != $ready || ([read_word $master 24] & 0xfffffffc) != 0x57524100} {
        error "work RAM clear requires a ready loader and a held guest"
    }
    master_write_32 $master 8 {0x434c5221}
    set deadline [expr {[clock milliseconds] + $timeout_ms}]
    while {1} {
        if {[read_word $master 4] != $ready} {error "work RAM clear lost memory readiness or guest reset"}
        set status [read_word $master 24]
        if {$status == 0x57524102} {return}
        if {$status != 0x57524101} {error [format "work RAM clear failed: 0x%08x" $status]}
        if {[clock milliseconds] >= $deadline} {error "work RAM clear timed out"}
        after 10
    }
}

proc de25dreamcast::capture_field {service path} {
    set master [claim_service master $service de25dreamcast-video]
    try {
        if {[read_word $master 0] != 0x44434c31 || [read_word $master 4] != 3} {
            error "Dreamcast loader does not identify a healthy running guest"
        }
        lassign [master_read_32 $master 12 3] control size field_address
        if {$field_address eq {} || !($control & 1)} {error "no active Dreamcast framebuffer"}
        set depth [expr {($control >> 2) & 3}]
        set row_words [expr {($size & 0x3ff) + 1}]
        set rows [expr {(($size >> 10) & 0x3ff) + 1}]
        set stride [expr {4 * ($row_words + (($size >> 20) & 0x3ff) - 1)}]
        set base [expr {$field_address & 0xffffff}]
        if {$depth > 1 || $stride < $row_words * 4 ||
            $base + ($rows - 1) * $stride + $row_words * 4 > 0x800000} {
            error "unsupported Dreamcast framebuffer layout"
        }
        set channel [open $path wb]
        try {
            for {set y 0} {$y < $rows} {incr y} {
                for {set offset 0} {$offset < $row_words} {incr offset 256} {
                    set count [expr {min(256, $row_words - $offset)}]
                    set address [expr {0x02000000 + $base + $y * $stride + $offset * 4}]
                    set words [master_read_32 $master $address $count]
                    if {[llength $words] != $count} {error "short Dreamcast framebuffer read"}
                    puts -nonewline $channel [binary format iu* $words]
                }
            }
        } finally {close $channel}
        if {[read_word $master 4] != 3} {error "Dreamcast memory fault during framebuffer read"}
        return [dict create width [expr {2 * $row_words}] height $rows depth $depth \
                    field [expr {$field_address >> 24}] address $base stride $stride]
    } finally {close_service master $master}
}

proc de25dreamcast::readback {service rom_path flash_path {payload_path {}}} {
    set rom [words $rom_path]
    set flash [words $flash_path]
    if {[llength $rom] == 0 || [llength $rom] > 524288 || [llength $flash] != 32768} {
        error "expected a ROM of up to 2 MiB and exactly 128 KiB of flash"
    }
    set master [claim_service master $service de25dreamcast]
    try {
        if {[read_word $master 0] != 0x44434c31} {error "Dreamcast loader ID mismatch"}
        await_word $master 4 1 5000
        stage $master 0x00800000 $rom
        stage $master 0x00a00000 $flash
        stage $master 0x01040000 {0}
        if {[read_word $master 4] != 1} {error "unexpected loader status before launch"}
        master_write_32 $master 8 {0x52554e21}
        await_word $master 4 3 5000
        if {$payload_path ne {}} {
            await_word $master 0x01040000 0x46455344 180000
            set payload [words $payload_path]
            if {[llength $payload] == 0 || [llength $payload] > 4096} {
                error "unexpected diagnostic disc payload size"
            }
            for {set offset 0} {$offset < [llength $payload]} {incr offset 256} {
                set chunk [lrange $payload $offset [expr {$offset + 255}]]
                set observed [master_read_32 $master [expr {0x01010000 + 4 * $offset}] [llength $chunk]]
                if {[lmap value $observed {expr {$value & 0xffffffff}}] ne $chunk} {
                    error "retail BIOS diagnostic payload differs in work RAM"
                }
            }
            return "PASS Dreamcast retail GDI boot, guest signature 0x46455344, [expr {4 * [llength $payload]}] payload bytes verified"
        }
        await_word $master 0x01040000 0x44435244 5000
        return "PASS Dreamcast LPDDR4 readback, guest signature 0x44435244"
    } finally {
        close_service master $master
    }
}
