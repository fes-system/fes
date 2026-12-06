// QEMU 10 TCG observes CL_GetDemoMessage in the locked DOS Quake executable.
// The WAV offsets align real mixer output with executed frame-gate instructions.
#include <qemu-plugin.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>

QEMU_PLUGIN_EXPORT int qemu_plugin_version = QEMU_PLUGIN_VERSION;
static FILE *trace;
static const char *wave_path;
static struct qemu_plugin_register *edx;
static GByteArray *value;

static void initialize(qemu_plugin_id_t id, unsigned int vcpu) {
    GArray *list = qemu_plugin_get_registers();
    for (unsigned int i = 0; i < list->len; ++i) {
        qemu_plugin_reg_descriptor reg = g_array_index(list, qemu_plugin_reg_descriptor, i);
        if (!strcmp(reg.name, "edx")) edx = reg.handle;
    }
    g_array_free(list, TRUE);
    value = g_byte_array_new();
}

static void observe(unsigned int vcpu, void *marker) {
    struct stat wave;
    if (stat(wave_path, &wave)) {
        perror(wave_path);
        return;
    }
    g_byte_array_set_size(value, 0);
    if (!edx || qemu_plugin_read_register(edx, value) != 4) abort();
    uint32_t frame;
    memcpy(&frame, value->data, sizeof(frame));
    fprintf(trace, "%s %lld %u\n", (const char *)marker, (long long)wave.st_size, GUINT32_FROM_LE(frame));
}

static void translate(qemu_plugin_id_t id, struct qemu_plugin_tb *tb) {
    const uint8_t gate[] = {0x89, 0x15, 0x8c, 0xc9, 0x06, 0};
    const uint8_t message[] = {0xb8, 1, 0, 0, 0};
    for (size_t i = 0; i < qemu_plugin_tb_n_insns(tb); ++i) {
        struct qemu_plugin_insn *insn = qemu_plugin_tb_get_insn(tb, i);
        uint64_t pc = qemu_plugin_insn_vaddr(insn);
        if (pc != 0x10003aad && pc != 0x10003ba2) continue;
        uint8_t bytes[15];
        size_t len = qemu_plugin_insn_data(insn, bytes, sizeof(bytes));
        if (pc == 0x10003aad && len == sizeof(gate) && !memcmp(gate, bytes, len))
            qemu_plugin_register_vcpu_insn_exec_cb(insn, observe, QEMU_PLUGIN_CB_R_REGS, "gate");
        if (pc == 0x10003ba2 && len == sizeof(message) && !memcmp(message, bytes, len))
            qemu_plugin_register_vcpu_insn_exec_cb(insn, observe, QEMU_PLUGIN_CB_R_REGS, "message");
    }
}

QEMU_PLUGIN_EXPORT int qemu_plugin_install(qemu_plugin_id_t id, const qemu_info_t *info,
                                           int argc, char **argv) {
    if (argc != 2 || strncmp(argv[0], "out=", 4) || strncmp(argv[1], "wav=", 4) ||
        !(trace = fopen(argv[0] + 4, "wx"))) return -1;
    wave_path = g_strdup(argv[1] + 4);
    setvbuf(trace, NULL, _IOLBF, 0);
    qemu_plugin_register_vcpu_init_cb(id, initialize);
    qemu_plugin_register_vcpu_tb_trans_cb(id, translate);
    return 0;
}
