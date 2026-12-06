/* QEMU 10.0 system-emulation probe, one vCPU. Capture three bounded samples
 * from original race code as the countdown runs. Output contains guest bytes
 * and is private fixture evidence, never a ROM or a distributable corpus. */
#include <qemu-plugin.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

QEMU_PLUGIN_EXPORT int qemu_plugin_version = QEMU_PLUGIN_VERSION;
enum { REGS = 11, SAMPLE = 16386 };
static const char *names[REGS] = {"eax", "ecx", "edx",    "ebx", "esp", "ebp",
                                  "esi", "edi", "eflags", "cs",  "eip"};
static struct qemu_plugin_register *regs[REGS];
static GByteArray *regbuf;
static GPtrArray *translations;
static qemu_plugin_u64 enabled;
static FILE *output;
static unsigned frame_offset, frame_count, stage, capture, skip, rows;
static unsigned hud;
static const unsigned signatures[] = {0x78007ff0, 0xfff0f3c0, 0x7800fc00, 0x1fc0f000,
                                      0x1f003e01, 0x78f0f1f0, 0x01f003e7};
struct instruction {
    uint32_t pc;
    uint8_t len, bytes[15];
};
static struct row {
    struct instruction insn;
    uint32_t r[REGS];
    uint32_t addr, value;
    unsigned accesses, width, write;
} row;

static void cpu_init(qemu_plugin_id_t id, unsigned cpu) {
    (void)id;
    if (cpu)
        abort();
    GArray *list = qemu_plugin_get_registers();
    for (unsigned i = 0; i < list->len; i++) {
        qemu_plugin_reg_descriptor d = g_array_index(list, qemu_plugin_reg_descriptor, i);
        for (unsigned j = 0; j < REGS; j++)
            if (!strcmp(d.name, names[j]))
                regs[j] = d.handle;
    }
    for (unsigned j = 0; j < REGS; j++)
        if (!regs[j]) {
            fprintf(stderr, "missing QEMU register %s\n", names[j]);
            abort();
        }
    g_array_free(list, TRUE);
    regbuf = g_byte_array_new();
}

static void dispatch(unsigned cpu, void *opaque) {
    if (skip) {
        --skip;
        return;
    }
    if (row.insn.len) {
        fprintf(output, "I %x %u ", row.insn.pc, row.insn.len);
        for (unsigned j = 0; j < row.insn.len; j++)
            fprintf(output, "%02x", row.insn.bytes[j]);
        for (unsigned j = 0; j < REGS; j++)
            fprintf(output, " %x", row.r[j]);
        fprintf(output, " %u %x %u %u %x\n", row.accesses, row.addr, row.width, row.write, row.value);
        if (++rows == SAMPLE) {
            fprintf(output, "END %u %u\n", capture, frame_count);
            fflush(output);
            row.insn.len = 0;
            qemu_plugin_u64_set(enabled, cpu, 0);
            return;
        }
    }
    memset(&row, 0, sizeof row);
    row.insn = *(const struct instruction *)opaque;
    for (unsigned j = 0; j < REGS; j++) {
        g_byte_array_set_size(regbuf, 0);
        if (qemu_plugin_read_register(regs[j], regbuf) < 2)
            abort();
        memcpy(&row.r[j], regbuf->data, MIN(regbuf->len, 4u));
    }
}

static void memory(unsigned cpu, qemu_plugin_meminfo_t info, uint64_t va, void *opaque) {
    (void)opaque;
    unsigned n = 1u << qemu_plugin_mem_size_shift(info);
    int store = qemu_plugin_mem_is_store(info);
    if (row.insn.len) {
        ++row.accesses;
        row.addr = va;
        row.width = n;
        row.write = store;
        row.value = qemu_plugin_mem_get_value(info).data.u64;
    }
    /* The retail game's verified native surface is one strictly ordered
     * stream of 16,000 dword writes to VGA. Check physical and virtual VA. */
    if (!store || n != 4 || va < 0xa0000 || va >= 0xa0000 + 64000)
        return;
    struct qemu_plugin_hwaddr *hw = qemu_plugin_get_hwaddr(info, va);
    if (!hw || qemu_plugin_hwaddr_phys_addr(hw) != va)
        return;
    unsigned off = va - 0xa0000;
    if (off == 0) {
        frame_offset = 0;
        hud = 0;
    }
    if (off != frame_offset) {
        frame_offset = 64001;
        return;
    }
    frame_offset += 4;
    for (unsigned y = 0; y < 2; y++) {
        unsigned pos = (y ? 25u : 18u) * 320 + 156;
        if (off < pos || off >= pos + 16)
            continue;
        uint32_t pixels = qemu_plugin_mem_get_value(info).data.u32;
        for (unsigned b = 0; b < 4; b++)
            if (((pixels >> (8 * b)) & 0xff) == 47)
                hud |= UINT32_C(1) << (y * 16 + off - pos + b);
    }
    if (frame_offset != 64000)
        return;
    ++frame_count;
    if (stage < 7 && signatures[stage] == hud) {
        fprintf(output, "HUD %u %u\n", 15 - stage, frame_count);
        if (stage == 1 || stage == 3 || stage == 6) {
            if (qemu_plugin_u64_get(enabled, cpu))
                abort();
            skip = capture * 50000;
            fprintf(output, "BEGIN %u %u %u\n", capture + 1, frame_count, skip);
            ++capture;
            rows = 0;
            qemu_plugin_u64_set(enabled, cpu, 1);
        }
        ++stage;
        fflush(output);
    }
}

static void translate(qemu_plugin_id_t id, struct qemu_plugin_tb *tb) {
    (void)id;
    for (unsigned i = 0; i < qemu_plugin_tb_n_insns(tb); i++) {
        struct qemu_plugin_insn *insn = qemu_plugin_tb_get_insn(tb, i);
        struct instruction *d = g_new0(struct instruction, 1);
        g_ptr_array_add(translations, d);
        d->pc = qemu_plugin_insn_vaddr(insn);
        d->len = qemu_plugin_insn_data(insn, d->bytes, sizeof d->bytes);
        if (!d->len || d->len != qemu_plugin_insn_size(insn))
            abort();
        qemu_plugin_register_vcpu_insn_exec_cond_cb(insn, dispatch, QEMU_PLUGIN_CB_R_REGS,
                                                    QEMU_PLUGIN_COND_EQ, enabled, 1, d);
        qemu_plugin_register_vcpu_mem_cb(insn, memory, QEMU_PLUGIN_CB_NO_REGS, QEMU_PLUGIN_MEM_RW, NULL);
    }
}

// All translated blocks have gone away when QEMU delivers a flush callback.
// The last sampled instruction is copied into row and survives across this boundary.
static void flush(qemu_plugin_id_t id) {
    (void)id;
    g_ptr_array_set_size(translations, 0);
}

QEMU_PLUGIN_EXPORT int qemu_plugin_install(qemu_plugin_id_t id, const qemu_info_t *info, int argc,
                                           char **argv) {
    if (!info->system_emulation || argc != 1 || strncmp(argv[0], "out=", 4) ||
        !(output = fopen(argv[0] + 4, "wx")))
        return 1;
    struct qemu_plugin_scoreboard *score = qemu_plugin_scoreboard_new(sizeof(uint64_t));
    enabled = qemu_plugin_scoreboard_u64(score);
    translations = g_ptr_array_new_with_free_func(g_free);
    qemu_plugin_register_flush_cb(id, flush);
    qemu_plugin_register_vcpu_init_cb(id, cpu_init);
    qemu_plugin_register_vcpu_tb_trans_cb(id, translate);
    return 0;
}
