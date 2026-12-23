/* SPDX-License-Identifier: BSD-3-Clause */
static void test_standard_window(void)
{
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
 const uint64_t bridge_gen=12;
 if(dreamcast_case) {
    assert(mac_window.active && pr_state.scanout_ste_live && !fes_nano_menu_mac_admit());
    assert(!fes_nano_standard_mac_scope(0,17,bridge_gen) && !fetch_reads);
    assert(standard_window_hw_identity(WINDOW_OPEN) && standard_window_hw_identity(WINDOW_CLOSE));
    assert(!standard_window_hw_identity(WINDOW_RUNNING));
    changed_scanout_build=1;
    assert(!standard_window_hw_identity(WINDOW_OPEN));
    changed_scanout_build=0;
    const unsigned regs[]={0,1,2,2,2,2,9,16,17,17,17,17,20};
    const uint32_t bits[]={1,1,1,2,4,8,1,1,1,2,4,8,1};
    for(unsigned i=0;i<sizeof(regs)/sizeof(regs[0]);i++) {
        dc_regs[regs[i]]^=bits[i];
        assert(!standard_window_hw_identity(WINDOW_OPEN) && !standard_window_hw_identity(WINDOW_CLOSE));
        dc_regs[regs[i]]^=bits[i];
    }
    dc_regs[20]|=1U<<31;
    dc_regs[17]|=2U<<16;
    assert(!standard_window_hw_identity(WINDOW_OPEN) && standard_window_hw_identity(WINDOW_CLOSE));
    return;
 }
 if(test_problem==5){
    changed_scanout_build=1; /* Mismatched live scanout build word. */
    assert(!fes_nano_menu_mac_admit() && !fes_nano_standard_mac_scope(0,17,bridge_gen) && fetch_reads==0);_exit(0);
 }
 assert(mac_window.active==1 && pr_state.scanout_ste_live==1 && registers[0x24/4]==13);
 assert(test_mac_load(0x94010000+832)==13ULL);
 assert(fes_nano_menu_mac_admit()==1 && fetch_reads==0);
 assert(fes_nano_standard_mac_scope(0,17,bridge_gen)==1 && !fes_nano_standard_mac_scope(0,18,bridge_gen) && fetch_reads==0);
 assert(!invoke(FES_EMBEDDED_MAC_ACQUIRE,6) && menu_mac.vmid==5 && !mac_window.displayed && fetch_reads==0);
 fes_mac_fixture_driver_start();assert(!invoke(FES_EMBEDDED_MAC_CONFIRM,7));
 assert(fes_nano_standard_mac_reserved()==1);
 assert(fes_nano_standard_mac_scope(8,17,bridge_gen)==1 && fetch_reads==0);
 assert(!fes_nano_standard_mac_scope(5,17,bridge_gen) && !fes_nano_standard_mac_scope(8,18,bridge_gen) &&
        !fes_nano_standard_mac_scope(8,17,bridge_gen+1U) && !fes_nano_owned_mac.failed && fetch_reads==0);
 if(test_problem==6){gp_error=1;assert(fes_nano_standard_mac_scope(8,17,bridge_gen)<0 &&
        fes_nano_owned_mac.failed && !fes_nano_menu_mac_source_safe() && fetch_reads==0);_exit(0);}
 fes_mac_fixture_driver_stop();assert(!invoke(FES_EMBEDDED_MAC_STOP,8));
 assert(menu_mac_idle() && mac_window.active && pr_state.scanout_ste_live && registers[0x24/4]==13 &&
        test_mac_load(0x94010000+832)==13ULL && !fes_nano_standard_mac_reserved() &&
        !fes_nano_standard_mac_scope(8,17,bridge_gen) && standard_mac_containment(bridge_gen,1) &&
        fetch_reads==0 && registers[0x98/4]==14);
#else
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
#endif
}
