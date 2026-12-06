/* SPDX-License-Identifier: BSD-3-Clause */
#define FES_NANO_TRNG_AFTER_MENU 1
#define FES_TEST_CONTROL_MAIN control_fixture_main
#include "control_return_test.c"

static void exercise(unsigned scenario)
{
    setup_completed();
    assert(identity_configured(&provider) == 1);
    if (scenario == 0) {
        assert(fes_nano_sdm_transfer_peek_header(0x1e001000U) < 0);
        return;
    }
    assert(!fes_nano_sdm_entropy_begin(1));
    uint32_t header = 0x1e001000U;
    switch (scenario) {
    case 2: header = 0x1e000085U; break; /* FCS denial with no data */
    case 3: header = 0x1f001000U; break; /* control job */
    case 4: header = 0x2e001000U; break; /* other client */
    case 5: header = 0x1e002000U; break; /* oversized */
    case 6: header |= 0x800U; break;     /* reserved bit */
    case 8: assert(!fes_nano_sdm_entropy_finish(0)); return;
    }
    int result = fes_nano_sdm_transfer_peek_header(header);
    if (scenario >= 3 && scenario <= 6) {
        assert(result < 0 && service_error);
        return;
    }
    assert(!result);
    if (scenario == 7) {
        assert(fes_nano_sdm_transfer_peek_header(header) < 0);
        return;
    }
    assert(!fes_nano_sdm_entropy_finish(1));
    assert(identity_configured(&provider) == 1);
}

int main(void)
{
    for (unsigned i = 0; i < 9; ++i) {
        pid_t child = fork();
        assert(child >= 0);
        if (!child) { exercise(i); _exit(0); }
        int status;
        assert(waitpid(child, &status, 0) == child && WIFEXITED(status) && !WEXITSTATUS(status));
    }
    puts("{\"cases\":9,\"hardware_actions\":false,\"status\":\"passed\"}");
    return 0;
}
