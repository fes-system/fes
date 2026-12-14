/* SPDX-License-Identifier: BSD-3-Clause */
static void test_standard_window(void)
{
 if(test_problem==5){
    changed_scanout_build=1; /* Mismatched live scanout build word. */
    assert(!fes_nano_menu_mac_admit() && !fes_nano_standard_mac_scope(0,17,11) && fetch_reads==0);_exit(0);
 }
 assert(fes_nano_menu_mac_admit()==1 && fetch_reads==0);
 assert(fes_nano_standard_mac_scope(0,17,11)==1 && !fes_nano_standard_mac_scope(0,18,11) && fetch_reads==0);
 assert(!invoke(FES_EMBEDDED_MAC_ACQUIRE,6) && menu_mac.vmid==5 && !mac_window.displayed && fetch_reads==0);
 fes_mac_fixture_driver_start();assert(!invoke(FES_EMBEDDED_MAC_CONFIRM,7));
 assert(fes_nano_standard_mac_reserved()==1);
 assert(fes_nano_standard_mac_scope(8,17,11)==1 && fetch_reads==0);
 assert(!fes_nano_standard_mac_scope(5,17,11) && !fes_nano_standard_mac_scope(8,18,11) &&
        !fes_nano_standard_mac_scope(8,17,12) && !fes_nano_owned_mac.failed && fetch_reads==0);
 if(test_problem==6){gp_error=1;assert(fes_nano_standard_mac_scope(8,17,11)<0 &&
        fes_nano_owned_mac.failed && !fes_nano_menu_mac_source_safe() && fetch_reads==0);_exit(0);}
 fes_mac_fixture_driver_stop();assert(!invoke(FES_EMBEDDED_MAC_STOP,8));
 assert(fes_nano_menu_mac_source_safe() && !mac_window.active && !fes_nano_standard_mac_reserved() &&
        !fes_nano_standard_mac_scope(8,17,11) && standard_mac_containment(11,1) &&
        fetch_reads==0 && registers[0x98/4]==8);
}
