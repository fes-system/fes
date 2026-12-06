// Optional QEMU 10 sidecar for the locked DOS Quake timedemo. The frame
// observer separately checks EDX 0..970 and the original message returns.
#include <qemu-plugin.h>
#include <inttypes.h>
#include <stddef.h>
#include <stdio.h>
#include <string.h>

QEMU_PLUGIN_EXPORT int qemu_plugin_version = QEMU_PLUGIN_VERSION;

enum { FpForms = 8 * 256 };
typedef struct {
    uint64_t text, other, repeated_strings;
    uint64_t fp[FpForms];
} counters;

static struct qemu_plugin_scoreboard *stats;
static counters initial;
static char *mnemonic[FpForms];
static unsigned gates;
static FILE *output;

static void at_gate(unsigned cpu, void *unused) {
    counters *now = qemu_plugin_scoreboard_find(stats, cpu);
    if (gates == 0) {
        initial = *now;
    } else if (gates == 970) {
        fprintf(output, "interval %" PRIu64 " %" PRIu64 " %" PRIu64 "\n",
                now->text - initial.text, now->other - initial.other,
                now->repeated_strings - initial.repeated_strings);
        for (unsigned i = 0; i < FpForms; i++) {
            uint64_t n = now->fp[i] - initial.fp[i];
            if (n)
                fprintf(output, "form %02x %02x %" PRIu64 " %s\n",
                        0xd8 + (i >> 8), i & 255, n, mnemonic[i]);
        }
    }
    gates++;
}

static bool prefix(uint8_t b) {
    switch (b) {
    case 0x26: case 0x2e: case 0x36: case 0x3e: case 0x64: case 0x65:
    case 0x66: case 0x67: case 0xf0: case 0xf2: case 0xf3:
        return true;
    default:
        return false;
    }
}

static void add(struct qemu_plugin_insn *insn, size_t offset) {
    qemu_plugin_u64 field = {stats, offset};
    qemu_plugin_register_vcpu_insn_exec_inline_per_vcpu(insn, QEMU_PLUGIN_INLINE_ADD_U64, field, 1);
}

static void translate(qemu_plugin_id_t id, struct qemu_plugin_tb *tb) {
    const uint8_t gate[] = {0x89, 0x15, 0x8c, 0xc9, 0x06, 0};
    for (size_t i = 0; i < qemu_plugin_tb_n_insns(tb); i++) {
        struct qemu_plugin_insn *insn = qemu_plugin_tb_get_insn(tb, i);
        uint64_t pc = qemu_plugin_insn_vaddr(insn);
        // COFF .text RVA 0x10a8, size 0x5a158, CS base 0x10000000.
        if (pc < 0x100010a8 || pc >= 0x1005b200) {
            add(insn, offsetof(counters, other));
            continue;
        }
        add(insn, offsetof(counters, text));
        uint8_t bytes[15];
        size_t n = qemu_plugin_insn_data(insn, bytes, sizeof(bytes));
        if (pc == 0x10003aad && n == sizeof(gate) && !memcmp(bytes, gate, n))
            qemu_plugin_register_vcpu_insn_exec_cb(insn, at_gate, QEMU_PLUGIN_CB_NO_REGS, NULL);
        size_t op = 0;
        bool rep = false;
        while (op < n && prefix(bytes[op])) {
            rep |= bytes[op] == 0xf2 || bytes[op] == 0xf3;
            op++;
        }
        if (op >= n) continue;
        if (rep && ((bytes[op] >= 0xa4 && bytes[op] <= 0xa7) ||
                    (bytes[op] >= 0xaa && bytes[op] <= 0xaf) ||
                    (bytes[op] >= 0x6c && bytes[op] <= 0x6f)))
            add(insn, offsetof(counters, repeated_strings));
        if (op + 1 >= n || bytes[op] < 0xd8 || bytes[op] > 0xdf) continue;
        unsigned form = (bytes[op] - 0xd8) * 256u + bytes[op + 1];
        add(insn, offsetof(counters, fp) + sizeof(uint64_t) * form);
        if (!mnemonic[form]) {
            char *dis = qemu_plugin_insn_disas(insn);
            mnemonic[form] = g_strndup(dis, strcspn(dis, " \t"));
            g_free(dis);
        }
    }
}

static void finish(qemu_plugin_id_t id, void *unused) {
    fprintf(output, "gates %u\n", gates);
    fclose(output);
    for (unsigned i = 0; i < FpForms; i++) g_free(mnemonic[i]);
    qemu_plugin_scoreboard_free(stats);
}

QEMU_PLUGIN_EXPORT int qemu_plugin_install(qemu_plugin_id_t id, const qemu_info_t *info,
                                           int argc, char **argv) {
    if (argc != 1 || strncmp(argv[0], "out=", 4) || !(output = fopen(argv[0] + 4, "wx")))
        return -1;
    stats = qemu_plugin_scoreboard_new(sizeof(counters));
    qemu_plugin_register_vcpu_tb_trans_cb(id, translate);
    qemu_plugin_register_atexit_cb(id, finish, NULL);
    return 0;
}
