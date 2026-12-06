// Bochs' level-5 CPU includes a local APIC. This CPU-only reference has no
// running timers. Reject any workload that tries to arm one.
#include "bochs.h"
#include "pc_system.h"
#include <stdexcept>
#include <cstring>

Bit32u apic_id_mask = 0xf;
bool simulate_xapic = false;

int bx_pc_system_c::register_timer_ticks(void*, bx_timer_handler_t, Bit64u, bool,
                                         bool active, const char* id) {
    if (active || std::strcmp(id, "lapic"))
        throw std::runtime_error("unexpected active timer in Bochs CPU-only oracle");
    return 0;
}

void bx_pc_system_c::deactivate_timer(unsigned id) {
    if (id != 0) throw std::runtime_error("unknown Bochs timer");
}

void bx_pc_system_c::activate_timer_ticks(unsigned, Bit64u, bool) {
    throw std::runtime_error("oracle workload requires an active APIC timer");
}
