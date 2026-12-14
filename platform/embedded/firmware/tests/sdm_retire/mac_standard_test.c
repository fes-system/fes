/* SPDX-License-Identifier: BSD-3-Clause */
/* Exercise MENU role transitions with SMMU-isolated standard-core Ethernet without C64 scope or fetch latches. */
#ifndef FES_NANO_SHARED_CORE_SHELL
#error requires_shared_core_shell_firmware
#endif
#ifdef FES_NANO_MAC_C64_SCOPE_SUPPLIER
#error requires_no_C64_scope_supplier
#endif
#include "mac_menu_test.c"
