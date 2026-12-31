"""Explicit retained-source transfer and separately bound repeated-load mode."""
import hashlib,importlib.util,json
from pathlib import Path
HERE=Path(__file__).resolve().parent
spec=importlib.util.spec_from_file_location('fes_input_arena',HERE/'nano_sdm_probe_profile.py');arena=importlib.util.module_from_spec(spec);spec.loader.exec_module(arena)
fit_spec=importlib.util.spec_from_file_location('fes_input_fit',HERE.parent/'nano/fit_layout.py');fit=importlib.util.module_from_spec(fit_spec);fit_spec.loader.exec_module(fit)
reader_spec=importlib.util.spec_from_file_location('fes_sdm_reader_profile',HERE/'nano_sdm_reader_profile.py');reader=importlib.util.module_from_spec(reader_spec);reader_spec.loader.exec_module(reader)
ethernet_spec=importlib.util.spec_from_file_location("fes_launcher_ethernet",HERE.parent/"nano/launcher_ethernet.py");ethernet=importlib.util.module_from_spec(ethernet_spec);ethernet_spec.loader.exec_module(ethernet)
CONTRACT=dict(format=22,scope='nano-retained-source-command-publication-v22',mode='input-transfer-retire-retained-continue',attempts=1,
 source_base=0x94800000,wire_base=0x14800000,payload_max=0x7ff000,page_bytes=4096,metadata_page=0x94fff000,
 arena_base=0x94000000,arena_bytes=0x10000,root_offset=0x4000,command_offset=0x8000,event_offset=0x9000,
 prepared_control=12,armed_control=13,source_stream=10,source_access='read-only-XN',other_streams='abort',
 transfer_bound_us=25000000,preparation_bound_us=4000000,command_bound_us=100000,
 preparation_command_policy=4,preparation_command_staging_bound_us=4000000,
 preparation_command_completion_origin='accepted-prepublication-counter-through-owned-valid-consumption',
 preparation_command_completion_bound_us=100000,preparation_command_final_origin='original-command-and-enclosing-preparation',
 clock_origin='before-additional-source-SHA384',table_recheck_words=0,callback_bytes=256,
 source_digest='full-SHA384-before-preparation-and-per-SMC-bounds-and-metadata-checks',
 reply_selection='fixed-ATF-expected-submission-job',DATA_reply_words=0,job_ids=14,
 status='IDLE-NSTATUS-CONF_DONE-INIT_DONE',continuation_before_configuration_commit=True,
 continuation_attempts=1,continuation_replay=False,
 postconfiguration_control='explicit-live-retained-completed-native-owner',
 control_command=4,control_client=1,control_job=15,control_reply_words=6,
 control_inflight=1,control_tables='software-only-no-table-rescan',
 control_view='software-owner-phase-binding-queue-only-no-fresh-24-register-reread',
 control_mailbox='stable-empty-parser-descriptors-bitmap-and-FIFOs-no-ACK',
 control_bound='existing-vendor-bounded-sync-parser',control_DATA_reopen=False,reader_route=dict(reader.CONTRACT),
 continuation_scope='live-engine-and-fresh-final-view-under-original-retirement-bound',
 buffers='retained-on-every-outcome',mapping_retirement='abort-invalidate-disable-retained',automatic_reset=False,replay=False,
 physical_qualification=False,ordinary_runtime_activation=False,build_tag='cold-chain-prefix-16-hex',boot_fit=dict(fit.CONTRACT),compiler_stack_records='selected-units',final_counter_owner_scope='fresh-after-read',pretransfer_mailbox='vendor-parser-until-preparation-attempt',retirement_bound_us=4000000,retirement_controls=[13,12,8,0],retirement_queue_pointers=[6,12],retirement_abort=0x100000,retirement_allow_bypass=False,retirement_memory_reuse=False,retirement_timing='existing-guard-samples-v1',retirement_timing_phases=7,retirement_timing_added_clock_reads=0,retirement_register_batch_rows=24,retirement_table_guard_bytes=4096,retirement_fresh_prewrite_registers=24,retirement_command_snapshot='owned-fixed-24-register-superset',retirement_command_snapshot_rows=24)
CONTRACT.update(retirement_command_clock='fresh-counter-monotonic-source-and-retirement-bounds',
                retirement_command_ownership='fresh-before-and-after-fixed-register-view-and-binding',
                retirement_command_progress='owned-fixed-register-view-then-fresh-consumer',
                retirement_command_progress_rows=24,
                retirement_command_observation='accepted-prepublication-counter-and-raw-samples-v3',
                retirement_command_observation_added_reads=0,
                retirement_command_observation_stages=11,
                retirement_command_bound_scope='accepted-prepublication-counter-through-owned-valid-consumption',
                retirement_command_staging_bound_us=2000000,
                retirement_command_completion_bound_us=1000000,
                retirement_command_policy=3,
                retirement_command_publication='owned-prewrite-guard-counter-before-producer-write',
                retirement_final_validation_bound_us=4000000,
                retirement_final_validation_origin='original-command-and-enclosing-retirement',
                retirement_final_validation_policy='publication-timed-retirement-final-snapshots')
_rearm_spec=importlib.util.spec_from_file_location('fes_source_rearm_profile',HERE/'nano_sdm_rearm_profile.py')
rearm=importlib.util.module_from_spec(_rearm_spec);_rearm_spec.loader.exec_module(rearm)
REARM_CONTRACT=rearm.contract(CONTRACT)
RECOVERY_CONTRACT=json.loads(json.dumps(REARM_CONTRACT))
RECOVERY_CONTRACT.update(format=24,scope='nano-source-rearm-terminal-cold-recovery-v24',automatic_reset=True,
 terminal_recovery=dict(attempts=1,trigger='completed-source-retirement-or-continuation-failure',
  ownership='revoked-boot-private-binding-and-fresh-cold-CPU-USB-PIO-containment',
  scope_bound_us=1000000,clock_origin='fresh-terminal-recovery-entry',
  request='fixed-vendor-cold-job15-command0x47-zero-args',
  source='retained-on-all-outcomes',resume=False,replay=False,reset_completion=False,
  post_reset_admission='fresh-boot-loader-devices-epoch-required',physical_qualification=False))
MENU_C=('nano_mac_phy.c','nano_mac_channel.c')
MENU_H=('nano_mac_menu.inc','nano_mac_phy.h','nano_mac_phy_platform.inc','nano_mac_channel.h','generated/fes_embedded_c64_scope.h')
C64_H=('nano_mac_c64.inc','nano_mac_c64_source.h')
PR_H=('nano_pr_shell.inc','nano_pr_smc.inc','generated/fes_de25_pr_control.h','generated/fes_de25_hps_window.h')
FILES=C64_H+MENU_C+MENU_H+PR_H+('nano_mac_coexist.inc','nano_mac_table_trial.inc','nano_mac_handoff.inc','nano_sdm_input_profile.py','nano_sdm_rearm_profile.py','sdm_input_vendor_service.c','sdm_input_vendor_mailbox.c','sdm_input_mailbox.h',
 'nano_sdm_source_platform.inc','nano_sdm_input_finish.inc','input_tables.c','input_tables.h','input_transfer.c','input_transfer.h',
 'input_transfer_service.c','input_transfer_service.h','sdm_input_probe_setup.c','sdm_input_probe_setup.h','command_queue.c','command_queue.h','source_retire.c','source_retire.h','nano_sdm_retire_platform.inc','nano_sdm_control_platform.inc','nano_sdm_control_mailbox.inc','nano_sdm_reader_profile.py','nano_sdm_reader.h','nano_sdm_reader.c','nano_sdm_reader_platform.inc','nano_sdm_release_platform.inc','nano_sdm_rearm_platform.inc','nano_sdm_recovery_platform.inc')
C_FILES=('input_tables.c','input_transfer.c','input_transfer_service.c','probe_setup.c','command_queue.c','source_retire.c','nano_sdm_reader.c')
H_FILES=('input_tables.h','input_transfer.h','input_transfer_service.h','probe_setup.h','command_queue.h','nano_sdm_source_platform.inc','nano_sdm_input_finish.inc','source_retire.h','nano_sdm_retire_platform.inc','nano_sdm_control_platform.inc','nano_sdm_control_mailbox.inc','nano_sdm_reader.h','nano_sdm_reader_platform.inc','nano_sdm_release_platform.inc','nano_sdm_rearm_platform.inc','nano_sdm_recovery_platform.inc')
SERVICE=Path('plat/intel/soc/common/socfpga_sip_svc.c');MAILBOX=Path('plat/intel/soc/common/soc/socfpga_mailbox.c');MAILBOX_HEADER=Path('plat/intel/soc/common/include/socfpga_mailbox.h')
PLATFORM=Path('plat/intel/soc/common/nano_cold_platform.c');LD=Path('bl31/bl31.ld.S');MK=Path('plat/intel/soc/agilex5/platform.mk');HEADER=Path('plat/intel/soc/common/include/fes_nano_cold_profile.h')
NAMES=tuple('plat/intel/soc/common/'+n for n in C_FILES)+tuple('plat/intel/soc/common/include/'+n for n in H_FILES)+tuple(map(str,(SERVICE,MAILBOX,MAILBOX_HEADER,PLATFORM,LD,MK,HEADER)))
INPUT_SERVICE='a1c86ef498b26f8b72e9871a3d669f0d1d7c5a2717a35d493a85b80074556375'
INPUT_MAILBOX='bbfe0bff74a71977e204b36731557707c073e93d1a6f3b8b3dfbaef0b3c5ba1b'
INPUT_HEADER='2657b7855b4dbdc586ee7459be67c602239ea1c555143f28bd3e40e9fabb84e3'
def sha(p):return hashlib.sha256(Path(p).read_bytes()).hexdigest()
def inputs():return [HERE/n for n in FILES]
def selected(profile,enabled,*,source_rearm=False,source_recovery=False):
 if type(enabled) is not bool:raise ValueError('explicit boolean SDM input transfer selection required')
 if type(source_rearm) is not bool or source_rearm and not enabled:raise ValueError('explicit source rearm requires selected SDM input transfer')
 if type(source_recovery) is not bool or source_recovery and not source_rearm:raise ValueError('terminal cold recovery requires explicit source rearm')
 if not enabled:return None
 if not isinstance(profile,dict) or profile.get('sdm_arm_probe') is not None or profile.get('sdm_fault64') is not None:
  raise ValueError('SDM input, fault64 and arm-only modes are mutually exclusive')
 if (profile.get('firmware_mmu') is None or profile.get('firmware_ram') is None or profile.get('usb_shared') is not True or
     profile.get('sd_pio') is not True or profile.get('configuration_retained') is not True or profile.get('capability_observation',{}).get('format')!=2 or
     not profile.get('hps_menu_program') or not profile.get('hps_program_platform')):
  raise ValueError('SDM input transfer requires complete retained-source mapped shared-device capability/MENU profile')
 mapping=profile.get('cpu_mapping') or {};configuration=profile.get('hps_configuration') or {}
 if tuple(mapping.get(k) for k in ('ram_base','ram_bytes','dma_base','dma_bytes','reader_base','reader_bytes'))!=(0x84000000,0x10000000,0x94800000,0x800000,0x95000000,0x800000) or configuration.get('base')!=0x94800000:
  raise ValueError('SDM input transfer requires pinned heap/source/reader exclusions')
 fit.checked(profile.get('boot_fit'))
 reader.checked(profile)
 if source_rearm:rearm.checked_cpu_binding(profile)
 return json.loads(json.dumps(RECOVERY_CONTRACT if source_recovery else REARM_CONTRACT if source_rearm else CONTRACT))
def checked(profile):
 v=profile.get('sdm_input_transfer') if isinstance(profile,dict) else None
 if v is None:return None
 recovery=rearm.same(v,RECOVERY_CONTRACT)
 warm=recovery or rearm.same(v,REARM_CONTRACT)
 if not warm and not rearm.same(v,CONTRACT):raise ValueError('unsupported SDM input transfer contract')
 if not warm and profile.get('sdm_cpu_rearm') is not None:raise ValueError('CPU rearm requires its repeated-load SDM contract')
 return selected(profile,True,source_rearm=warm,source_recovery=recovery)
def mac_handoff_contract(profile):
 contract=checked(profile)
 if not contract or contract['format'] not in (23,24) or profile.get('sd_dma',False) is not False:
  raise ValueError('MAC handoff requires a retained PIO source with explicit source rearm')
 return dict(format=1,scope='de25-retired-sdm-mac-boundary',sdm_sid=10,mac_sid=1,
             pool_base=0x95c00000,page_bytes=4096,page_access=['RW','R','R','W','W'],
             mac_grant=False,translation_published=False,hardware_accepted=False)
def checked_mac_handoff(profile):
 if not isinstance(profile,dict) or 'mac_handoff' not in profile:return False
 if not rearm.same(profile['mac_handoff'],mac_handoff_contract(profile)):
  raise ValueError('incomplete retained MAC handoff contract')
 return True
def mac_table_trial_contract(profile,entry_base):
 if not checked_mac_handoff(profile) or type(entry_base) is not int or entry_base!=0x96080000:
  raise ValueError('MAC table trial requires the matched PIO handoff and entry staging envelope')
 return dict(format=1,scope='contained-inactive-mac-table-switch',base=0x94010000,bytes=0x7000,
             entry_base=entry_base,vmid=2,stream=1,other_streams='abort',translation_enabled=False,
             require_source_base_restoration=True,queue_commands=0,mac_grant=False)
def checked_mac_table_trial(profile):
 if not isinstance(profile,dict) or 'mac_table_trial' not in profile:return False
 expected=mac_table_trial_contract(profile,0x96080000)
 if not rearm.same(profile['mac_table_trial'],expected):raise ValueError('incomplete inactive MAC table trial contract')
 return True
def mac_coexistence_contract(profile):
 if not checked_mac_table_trial(profile):raise ValueError('coexistence trial requires the contained MAC table trial')
 return dict(format=1,scope='secure-menu-with-reset-held-translated-mac',command_queue=0x94018000,event_queue=0x94019000,
             secure_stream=1,nonsecure_stream=1,sdm_stream=10,vmid=2,commands=16,
             source_cursor_restored=True,require_displayed_frame=True,mac_reset_held=True,mac_grant=False)
def checked_mac_coexistence(profile):
 if not isinstance(profile,dict) or 'mac_coexistence_trial' not in profile:return False
 if not rearm.same(profile['mac_coexistence_trial'],mac_coexistence_contract(profile)):raise ValueError('incomplete MAC coexistence trial contract')
 return True
def mac_c64_scope_contract(profile):
 if not checked_mac_coexistence(profile):raise ValueError('C64 MAC scope requires translated reader qualification')
 launcher=profile.get('launcher_ethernet')
 record=launcher.get('c64_scope') if isinstance(launcher,dict) else None
 marker=ethernet.c64_marker(record)
 expected=dict(ethernet.contract(),c64_scope=record,network_scope='published-menu-and-matched-c64')
 if not rearm.same(launcher,expected):
  raise ValueError('C64 MAC scope requires the matched paired launcher')
 return dict(scope='source-bound-live-c64-gp',mac_sid=1,bridge_reset=13,
             mandatory='secure-owner-epoch-bridge-and-confirmed-mac-generation',
             identity_marker=marker,hardware_accepted=False)
def checked_mac_c64_scope(profile):
 if not isinstance(profile,dict) or 'mac_c64_scope_supplier' not in profile:return False
 if not rearm.same(profile['mac_c64_scope_supplier'],mac_c64_scope_contract(profile)):
  raise ValueError('incomplete C64 MAC scope supplier')
 return True
def mac_menu_contract(profile):
 if not checked_mac_coexistence(profile):raise ValueError('published-MENU MAC supplier requires the translated reader qualification')
 scoped=checked_mac_c64_scope(profile)
 if not scoped and not rearm.same(profile.get('launcher_ethernet'),ethernet.contract()):
  raise ValueError('published-MENU MAC requires the actual paired native launcher')
 return dict(format=1,scope='published-secure-menu-only',admission='displayed-fms1-zero-underflow',
             mac_sid=1,sdm_sid=10,fresh_vmid=True,grant_reset='tsn0-and-ecc-only',
             phy='ksz9031-1000-full-restored',drain='rx-tx-axi-mtl-and-private-arena',retained_us=10000,
             c64='matched-c64-scope' if scoped else 'network-paused-until-next-menu',hardware_accepted=False)
def checked_mac_menu(profile):
 if not isinstance(profile,dict) or 'mac_menu_supplier' not in profile:return False
 if not rearm.same(profile['mac_menu_supplier'],mac_menu_contract(profile)):raise ValueError('incomplete published MENU supplier')
 return True
def checked_pr_shell(profile):
 if not isinstance(profile,dict) or 'pr_shell' not in profile:return False
 v=profile['pr_shell']
 if type(v) is not bool:raise ValueError('explicit boolean PR shell selection required')
 if v and (not checked_mac_menu(profile) or profile.get('shared_core_shell') is not True or profile.get('sd_shared') is not True):
  raise ValueError('PR shell requires MENU MAC supplier, shared core shell, and shared PIO SD')
 return v
def trial_linker(text,coexistence=False,pr_shell=False):
 anchor='    /DISCARD/ : {'
 if text.count(anchor)!=1 or '__FES_MAC_TABLE_' in text or '__FES_PR_TABLES_' in text:raise ValueError('fresh MAC table reservation required')
 memory='    SMMU_PROBE (rw!a): ORIGIN = 0x94000000, LENGTH = 0x10000'
 if text.count(memory)!=1:raise ValueError('fixed SDM table reservation required')
 if pr_shell and not coexistence:raise ValueError('PR shell linker layout requires MAC coexistence')
 extra_mem='\n    PR_TABLES (rw!a): ORIGIN = 0x9401a000, LENGTH = 0xb000' if pr_shell else ''
 text=text.replace(memory,memory+'\n    MAC_TABLE (rw!a): ORIGIN = 0x94010000, LENGTH = 0x7000'+extra_mem)
 if coexistence:
  text=text.replace(memory,memory+'\n    MAC_QUEUES (rw!a): ORIGIN = 0x94018000, LENGTH = 0x2000')
  text=text.replace(anchor,"    .fes_mac_queues 0x94018000 (NOLOAD) : { __FES_MAC_QUEUES_START__ = .; . += 0x2000; __FES_MAC_QUEUES_END__ = .; } >MAC_QUEUES :NONE\n"+anchor)
 if pr_shell:
  text=text.replace(anchor,"    .fes_pr_tables 0x9401a000 (NOLOAD) : { __FES_PR_TABLES_START__ = .; . += 0xb000; __FES_PR_TABLES_END__ = .; } >PR_TABLES :NONE\n"+anchor)
 return text.replace(anchor,'''    .fes_mac_table 0x94010000 (NOLOAD) : {
        __FES_MAC_TABLE_START__ = .; . += 0x7000; __FES_MAC_TABLE_END__ = .;
    } >MAC_TABLE :NONE
    ASSERT(__FES_SMMU_PROBE_END__ == __FES_MAC_TABLE_START__, "MAC and SDM table reservations differ")
    ASSERT(__FES_MAC_TABLE_END__ <= 0x94200000, "MAC tables leave the verified EL3 mapping")
'''+anchor)
def installed_headers(profile):
 return H_FILES+(('nano_mac_handoff.inc',) if checked_mac_handoff(profile) else ())+(('nano_mac_table_trial.inc',) if checked_mac_table_trial(profile) else ())+(('nano_mac_coexist.inc',) if checked_mac_coexistence(profile) else ())+(MENU_H if checked_mac_menu(profile) else ())+(C64_H if checked_mac_c64_scope(profile) else ())+(PR_H if checked_pr_shell(profile) else ())
def installed_names(profile):
 return NAMES+tuple('plat/intel/soc/common/'+name for name in (MENU_C if checked_mac_menu(profile) else ()))+tuple('plat/intel/soc/common/include/'+name for name in installed_headers(profile)[len(H_FILES):])
def verify_handoff_header(source,profile):
 content=(Path(source)/HEADER).read_text().splitlines()
 for name,active in [('FES_NANO_MAC_HANDOFF',checked_mac_handoff(profile)),('FES_NANO_MAC_TABLE_TRIAL',checked_mac_table_trial(profile)),('FES_NANO_MAC_COEXISTENCE_TRIAL',checked_mac_coexistence(profile)),('FES_NANO_MAC_MENU_SUPPLIER',checked_mac_menu(profile)),('FES_NANO_MAC_C64_SCOPE_SUPPLIER',checked_mac_c64_scope(profile)),('FES_NANO_PR_SHELL',checked_pr_shell(profile))]:
  if [line for line in content if name in line]!=(['#define '+name+' 1'] if active else []):
   raise ValueError('unexpected MAC handoff build selection')
def header(profile):
 handoff='#define FES_NANO_MAC_HANDOFF 1\n' if checked_mac_handoff(profile) else ''
 if checked_pr_shell(profile):handoff+='#define FES_NANO_PR_SHELL 1\n'
 if checked_mac_c64_scope(profile):
  if not checked_mac_menu(profile):raise ValueError('C64 scope lacks confirmed MENU supplier selection')
  handoff+='#define FES_NANO_MAC_C64_SCOPE_SUPPLIER 1\n'
 if checked_mac_menu(profile):handoff+='#define FES_NANO_MAC_MENU_SUPPLIER 1\n'
 if checked_mac_coexistence(profile):handoff+='#define FES_NANO_MAC_COEXISTENCE_TRIAL 1\n'
 if checked_mac_table_trial(profile):handoff+='#define FES_NANO_MAC_TABLE_TRIAL 1\n'
 if checked(profile) is None:return '#define FES_NANO_SDM_SOURCE_RELEASE 0\n#define FES_NANO_SDM_COLD_RECOVERY 0\n#define FES_NANO_RETAINED_READER_ROUTE 0\n#define FES_NANO_SDM_INPUT_TRANSFER 0\n#define FES_NANO_SDM_SOURCE_LEASE 0\n#define FES_NANO_SDM_RETIRE_SOURCE 0\n#define FES_NANO_RETIRE_TIMING 0\n#define FES_NANO_RETIRE_QUEUE_OBSERVE 0\n#define FES_NANO_RETIRE_BATCHED_OBSERVE 0\n'
 chain=profile.get('chain_sha256','')
 if len(chain)!=64 or any(c not in '0123456789abcdef' for c in chain):raise ValueError('complete input transfer chain required')
 return (handoff+'#define FES_NANO_SDM_SOURCE_RELEASE '+str(int(checked(profile)['format'] in (23,24)))+'\n#define FES_NANO_SDM_COLD_RECOVERY '+str(int(checked(profile)['format']==24))+'\n#define FES_NANO_SDM_INPUT_TRANSFER 1\n#define FES_NANO_SDM_SOURCE_LEASE 1\n#define FES_NANO_SDM_RETIRE_SOURCE 1\n#define FES_NANO_RETIRE_TIMING 1\n#define FES_NANO_RETIRE_QUEUE_OBSERVE 1\n#define FES_NANO_RETIRE_BATCHED_OBSERVE 1\n#define FES_NANO_INPUT_BUILD "'+chain[:16]+'"\n'
  '#define FES_NANO_RETAINED_READER_ROUTE 1\n#define FES_NANO_READER_ROUTE_SHA '+chr(34)+reader.digest(reader.checked(profile))+chr(34)+'\n'
  '#define FES_NANO_PROBE_HEAP_FIRST 0x84000000ULL\n#define FES_NANO_PROBE_HEAP_LAST 0x94000000ULL\n')
def install(source,profile,start,mmu,ram,mailbox):
 checked_mac_handoff(profile)
 checked_mac_table_trial(profile)
 if checked(profile) is None:return None
 if not all(isinstance(v,dict) for v in (start,mmu,ram,mailbox)) or start.get('generated_sha256')!=INPUT_SERVICE:
  raise ValueError('complete exact START/MMU/RAM/mailbox prerequisites required')
 if (not isinstance(ram.get('sources'),dict) or str(PLATFORM) not in ram['sources'] or
     not isinstance(mmu.get('sources'),dict) or mailbox.get('generated_sha256')!=INPUT_MAILBOX or mailbox.get('header_sha256')!=INPUT_HEADER or
     start.get('mailbox_generated_sha256')!=INPUT_MAILBOX):raise ValueError('bound source/MMU/RAM/mailbox state required')
 source=Path(source)
 for p,h in ((SERVICE,INPUT_SERVICE),(MAILBOX,INPUT_MAILBOX),(MAILBOX_HEADER,INPUT_HEADER)):
  if sha(source/p)!=h:raise ValueError('exact reviewed source bytes required for '+str(p))
 verify_handoff_header(source,profile)
 common=source/'plat/intel/soc/common';include=common/'include'
 selected_c=C_FILES+(MENU_C if checked_mac_menu(profile) else ())
 if any((directory/n).exists() for directory,names in ((common,selected_c),(include,installed_headers(profile))) for n in names):raise ValueError('fresh SDM input export required')
 if header(profile) not in (source/HEADER).read_text() or '#define FES_NANO_SDM_FAULT64 0\n' not in (source/HEADER).read_text() or '#define FES_NANO_SDM_ARM_PROBE 0\n' not in (source/HEADER).read_text():
  raise ValueError('exclusive SDM input selection required')
 for directory,names in ((common,selected_c),(include,installed_headers(profile))):
  for n in names:(directory/n).parent.mkdir(parents=True,exist_ok=True);(directory/n).write_bytes((HERE/({'probe_setup.c':'sdm_input_probe_setup.c','probe_setup.h':'sdm_input_probe_setup.h'}.get(n,n))).read_bytes())
 for p,n in ((SERVICE,'sdm_input_vendor_service.c'),(MAILBOX,'sdm_input_vendor_mailbox.c'),(MAILBOX_HEADER,'sdm_input_mailbox.h')):(source/p).write_bytes((HERE/({'probe_setup.c':'sdm_input_probe_setup.c','probe_setup.h':'sdm_input_probe_setup.h'}.get(n,n))).read_bytes())
 if checked_pr_shell(profile):
  svc_anchor='/* Inserted after the pinned configuration engine; reuse its state/buffers. */'
  decl_anchor='    int status = INTEL_SIP_SMC_STATUS_REJECTED;\n'
  cfg_anchor=('    unsigned is_config_call=(fid==INTEL_SIP_SMC_FPGA_CONFIG_START ||\n'
              '        fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE ||\n'
              '        fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE ||\n'
              '        fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE ||\n')
  fin_anchor=('    if((fid==INTEL_SIP_SMC_FPGA_CONFIG_START || fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE ||\n'
              '        fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE || fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE) &&\n'
              '       r[0]!=INTEL_SIP_SMC_STATUS_OK && r[0]!=INTEL_SIP_SMC_STATUS_BUSY)\n'
              '        fes_nano_sdm_source_finish((uint32_t)r[0],(uint32_t)r[1]);\n')
  svc_text=(source/SERVICE).read_text()
  if svc_text.count(svc_anchor)!=1 or svc_text.count(decl_anchor)!=1 or svc_text.count(cfg_anchor)!=1 or svc_text.count(fin_anchor)!=1:
   raise ValueError('unexpected SDM input vendor service anchor for PR shell')
  svc_text=svc_text.replace(svc_anchor,'#include "nano_pr_smc.inc"\n'+svc_anchor)
  svc_text=svc_text.replace(decl_anchor,decl_anchor+'    unsigned is_pr_smc=0;\n')
  svc_text=svc_text.replace(cfg_anchor,
   '    is_pr_smc=fes_nano_pr_active() &&\n'
   '        (fid==INTEL_SIP_SMC_FPGA_CONFIG_START ||\n'
   '         fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE ||\n'
   '         fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE ||\n'
   '         fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE);\n'
   '    unsigned is_config_call=((!is_pr_smc && (fid==INTEL_SIP_SMC_FPGA_CONFIG_START ||\n'
   '        fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE ||\n'
   '        fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE ||\n'
   '        fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE)) ||\n')
  svc_text=svc_text.replace(fin_anchor,
   '    if(!is_pr_smc && (fid==INTEL_SIP_SMC_FPGA_CONFIG_START || fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE ||\n'
   '        fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE || fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE) &&\n'
   '       r[0]!=INTEL_SIP_SMC_STATUS_OK && r[0]!=INTEL_SIP_SMC_STATUS_BUSY)\n'
   '        fes_nano_sdm_source_finish((uint32_t)r[0],(uint32_t)r[1]);\n')
  (source/SERVICE).write_text(svc_text)
 (source/PLATFORM).write_text((source/PLATFORM).read_text()+'\n#if defined(FES_NANO_SDM_SOURCE_LEASE) && FES_NANO_SDM_SOURCE_LEASE\n#include "nano_sdm_source_platform.inc"\n#endif\n')
 layout=arena.memory_source((source/LD).read_text())
 (source/LD).write_text(trial_linker(layout,checked_mac_coexistence(profile),pr_shell=checked_pr_shell(profile)) if checked_mac_table_trial(profile) else layout)
 (source/MK).write_text((source/MK).read_text()+'\nBL31_SOURCES += '+' '.join('plat/intel/soc/common/'+n for n in selected_c)+'\n'+('TF_CFLAGS += -DFES_NANO_PR_SHELL=1\n' if checked_pr_shell(profile) else ''))
 if checked_mac_c64_scope(profile):
  with (source/MK).open('a') as opts:
   opts.write('$(BUILD_PLAT)/bl31/nano_boot.o: override CFLAGS += -DFES_NANO_MAC_C64_SCOPE_SUPPLIER=1\n')
 if checked_mac_menu(profile):
  with (source/MK).open('a') as opts:
   for name in ('nano_cold','nano_usb_composition','nano_boot'):opts.write('$(BUILD_PLAT)/bl31/'+name+'.o: override CFLAGS += -DFES_NANO_MAC_MENU_SUPPLIER=1\n')
 (source/MK).write_text((source/MK).read_text()+''.join('$(BUILD_PLAT)/bl31/'+n+'.o: override CFLAGS += -fstack-usage\n' for n in ('nano_cold_platform','socfpga_sip_svc','socfpga_mailbox',*[Path(n).stem for n in C_FILES])))
 mmu['sources'][str(LD)]=sha(source/LD);mmu['sources'][str(MK)]=sha(source/MK)
 if str(PLATFORM) not in ram.get('sources',{}):raise ValueError('bound cold provider required')
 ram['sources'][str(PLATFORM)]=sha(source/PLATFORM)
 start['pre_sdm_input_generated_sha256']=start['generated_sha256'];start['generated_sha256']=sha(source/SERVICE)
 start['pre_sdm_input_mailbox_sha256']=start['mailbox_generated_sha256'];start['mailbox_generated_sha256']=sha(source/MAILBOX)
 mailbox['pre_sdm_input_generated_sha256']=mailbox['generated_sha256'];mailbox['generated_sha256']=sha(source/MAILBOX)
 mailbox['pre_sdm_input_header_sha256']=mailbox['header_sha256'];mailbox['header_sha256']=sha(source/MAILBOX_HEADER)
 return dict(contract=checked(profile),sources={n:sha(source/n) for n in installed_names(profile)})
def verify_installed(source,binding,profile):
 checked_mac_handoff(profile)
 checked_mac_table_trial(profile)
 if checked(profile) is None:
  if binding is not None:raise ValueError('unselected SDM input binding')
  return
 if not isinstance(binding,dict) or not rearm.same(binding.get('contract'),checked(profile)) or set(binding.get('sources',{}))!=set(installed_names(profile)):raise ValueError('complete input binding required')
 verify_handoff_header(source,profile)
 if any(sha(Path(source)/n)!=h for n,h in binding['sources'].items()):raise ValueError('input source changed')
 if header(profile) not in (Path(source)/HEADER).read_text():raise ValueError('input header changed')
def _symbol(image,name,expected_info,optional=False):
 import struct
 if image[:6]!=b'\x7fELF\x02\x01':raise ValueError('ELF64 little-endian image required')
 offset=struct.unpack_from('<Q',image,40)[0];stride,count=struct.unpack_from('<HH',image,58)
 if stride!=64 or not 0<count<=4096 or offset+stride*count>len(image):raise ValueError('complete static section table required')
 sections=[struct.unpack_from('<IIQQQQIIQQ',image,offset+i*stride) for i in range(count)];found=[]
 for s in sections:
  if s[1]!=2:continue
  if s[9]!=24 or s[5]%24 or s[4]+s[5]>len(image) or s[6]>=count:raise ValueError('bounded static symbols required')
  strings=sections[s[6]]
  if strings[1]!=3 or strings[4]+strings[5]>len(image):raise ValueError('bounded static names required')
  names=image[strings[4]:strings[4]+strings[5]]
  for at in range(s[4],s[4]+s[5],24):
   n,info,other,index,address,size=struct.unpack_from('<IBBHQQ',image,at)
   if n>=len(names):raise ValueError('bounded symbol name required')
   end=names.find(b'\0',n)
   if end<0:raise ValueError('terminated symbol name required')
   if names[n:end]!=name.encode():continue
   if info!=expected_info or not 0<index<count or not address or not size or size%4:raise ValueError('exact function binding required')
   owner=sections[index]
   if owner[1]!=1 or not owner[3]<=address or address+size>owner[3]+owner[5]:raise ValueError('symbol outside initialized section')
   if expected_info==1:  # private initialized object
    if owner[2]&7!=3:raise ValueError('MAC state requires writable non-executable firmware data')
    phoff=struct.unpack_from('<Q',image,32)[0];phsize,phcount=struct.unpack_from('<HH',image,54)
    if phsize!=56 or not 0<phcount<32 or phoff+phsize*phcount>len(image):raise ValueError('bounded firmware program headers required')
    contents=[]
    for i in range(phcount):
     kind,flags,file,va,pa,filesz,_,_=struct.unpack_from('<IIQQQQQQ',image,phoff+i*phsize)
     if kind==1 and va<=address and address+size<=va+filesz:
      if flags&6!=6 or va!=pa:raise ValueError('MAC state requires writable firmware load bytes')
      contents.append(image[file+address-va:file+address-va+size])
    if contents!=[bytes(size)]:raise ValueError('sealed zero-initialized MAC state required')
   elif not owner[2]&4:raise ValueError('helper must be bounded executable code')
   found.append(dict(address=address,bytes=size))
 if optional and not found:return None
 if len(found)!=1:raise ValueError('one selected function required')
 return found[0]
def private_function(image,name):return _symbol(image,name,2)
def strong_function(image,name):return _symbol(image,name,0x12)
def verify_image(image,profile):
 checked_mac_handoff(profile)
 checked_mac_table_trial(profile)
 if checked(profile) is None:return None
 import nano_firmware_ram as ram
 symbols=ram.symbols(image);retire_scope=private_function(image,'retire_owned');retire_tables=private_function(image,'retire_valid');private_scope=private_function(image,'sdm_input_final_scope')
 fixed={'__FES_SMMU_PROBE_START__':0x94000000,'__FES_SMMU_STREAMS__':0x94000000,'__FES_SMMU_SDM_ROOT__':0x94004000,'__FES_SMMU_CMDQ__':0x94008000,'__FES_SMMU_EVTQ__':0x94009000,'__FES_SMMU_PROBE_END__':0x94010000}
 roots=('fes_nano_sdm_source_prepare','fes_nano_sdm_source_start_ready','fes_nano_sdm_source_validate','fes_nano_sdm_source_finish','fes_nano_sdm_transfer_result','nano_probe_arm','nano_sdm_transfer_before','nano_sdm_transfer_response','nano_sdm_transfer_status_result','mailbox_read_response_async_expected','nano_source_retire','nano_source_continue','nano_cmdq_submit','fes_nano_sdm_transfer_control_begin','fes_nano_sdm_transfer_control_finish','fes_nano_sdm_source_control_ready','fes_nano_sdm_control_mailbox_idle','fes_nano_sdm_source_reader_ready','fes_nano_sdm_transfer_reader_ready','nano_sdm_reader_observed')
 if checked(profile)['format'] in (23,24):
  roots+=('fes_nano_platform_release_source','fes_nano_sdm_transfer_release_source',
          'fes_nano_sdm_transfer_source_released','fes_nano_sdm_vendor_source_idle','nano_probe_init_rearmed_input')
  for name in roots[-5:]:strong_function(image,name)
  if any(marker not in image for marker in (b'FES_NANO_SOURCE_RELEASE status=',b'FES_NANO_SOURCE_REARM status=')):
   raise ValueError('repeated-load release/rearm implementation markers absent')
 if checked(profile)['format']==24:
  roots+=('fes_nano_sdm_source_recover','fes_nano_bridge_platform_cold_reset_held','fes_nano_platform_cold_reset_request')
  for name in roots[-3:]:strong_function(image,name)
  private_function(image,'sdm_recovery_scope')
  if any(marker not in image for marker in (b'FES_NANO_RECOVERY_ATTEMPT build=',b'FES_NANO_RECOVERY_RETURN build=')):
   raise ValueError('selected terminal recovery implementation absent')
 if any(symbols.get(n,(0,))[0]!=v for n,v in fixed.items()) or any(n not in symbols for n in roots) or any(n in symbols for n in ('fes_nano_sdm_fault64_arm','fes_nano_sdm_probe_arm_park','fes_nano_sdm_input_arm_park')):
  raise ValueError('input arena/hooks absent or conflicting diagnostic installed')
 if any(marker not in image for marker in (profile['chain_sha256'][:16].encode(),b'FES_NANO_INPUT_RESULT build=',b'FES_NANO_RETIRE_RESULT build=',b'FES_NANO_RETIRE_TIMING build=',b'FES_NANO_RETIRE_QUEUE build=',b'FES_NANO_INPUT_CONTINUE build=',b'FES_NANO_INPUT_PARK retained=1 resume=0 activated=0')):raise ValueError('input build/terminal markers absent')
 handoff={}
 if checked_mac_handoff(profile):
  handoff['mac_handoff']=dict(contract=mac_handoff_contract(profile),
   freeze=private_function(image,'mac_handoff_freeze'),before_rearm=private_function(image,'mac_handoff_before_rearm'))
 elif any(_symbol(image,n,2,optional=True) for n in ('mac_handoff_freeze','mac_handoff_before_rearm')):
  raise ValueError('unselected retained MAC handoff in firmware')
 if checked_mac_table_trial(profile):
  for name,address in [('__FES_MAC_TABLE_START__',0x94010000),('__FES_MAC_TABLE_END__',0x94017000)]:
   if symbols.get(name,(0,))[0]!=address:raise ValueError('unbound MAC table reservation')
  handoff['mac_table_trial']=dict(contract=profile['mac_table_trial'],switch=private_function(image,'mac_table_switch_trial'))
 elif _symbol(image,'mac_table_switch_trial',2,optional=True):
  raise ValueError('unselected table switch in firmware')
 if checked_mac_coexistence(profile):
  for name,address in [('__FES_MAC_QUEUES_START__',0x94018000),('__FES_MAC_QUEUES_END__',0x9401a000)]:
   if symbols.get(name,(0,))[0]!=address:raise ValueError('unbound private MAC queue reservation')
  handoff['mac_coexistence_trial']=dict(contract=mac_coexistence_contract(profile),open=private_function(image,'mac_window_open'),close=private_function(image,'mac_window_close'),progress=strong_function(image,'fes_nano_mac_window_progress'))
 elif any(_symbol(image,n,2,optional=True) for n in ('mac_window_open','mac_window_close')):
  raise ValueError('unselected translated MENU trial in firmware')
 if checked_mac_menu(profile):
  state=_symbol(image,'menu_mac',1)
  start,length=state['address'],state['bytes']
  if length!=168 or not 0x80000000<=symbols['__DATA_START__'][0]<=start<start+length<=symbols['__DATA_END__'][0]<=0x80200000:
   raise ValueError('private MAC supplier state required in linked firmware data')
  hooks=('fes_nano_menu_mac_admit','fes_nano_menu_mac_reset_mask','fes_nano_menu_mac_source_safe','fes_nano_mac_phy_prepare','fes_nano_mac_phy_retire','fes_nano_mac_channel_prepare','fes_nano_mac_channel_confirm','fes_nano_mac_channel_drain','fes_nano_mac_channel_retained')
  handoff['mac_menu_supplier']=dict(contract=mac_menu_contract(profile),hooks={k:strong_function(image,k) for k in hooks},private_state=state)
 elif _symbol(image,'fes_nano_menu_mac_admit',0x12,optional=True):
  raise ValueError('unselected MAC supplier in firmware')
 if checked_mac_c64_scope(profile):
  state=_symbol(image,'c64_mac',1)
  start,length=state['address'],state['bytes']
  if length!=24 or not symbols['__DATA_START__'][0]<=start<start+length<=symbols['__DATA_END__'][0]:
   raise ValueError('private C64 MAC binding state required')
  hooks=('fes_nano_c64_mac_scope','fes_nano_c64_mac_reserved','fes_nano_boot_c64_mac_view')
  handoff['mac_c64_scope_supplier']=dict(contract=mac_c64_scope_contract(profile),private_state=state,
      hooks={name:strong_function(image,name) for name in hooks})
 elif _symbol(image,'fes_nano_c64_mac_scope',0x12,optional=True):
  raise ValueError('unselected C64 MAC scope in firmware')
 if checked_pr_shell(profile):
  for name,address in [('__FES_PR_TABLES_START__',0x9401a000),('__FES_PR_TABLES_END__',0x94025000)]:
   if symbols.get(name,(0,))[0]!=address:raise ValueError('unbound PR shell tables reservation')
  for hook in ('fes_nano_pr_prepare','fes_nano_pr_active','fes_nano_pr_start_begin','fes_nano_pr_accept_write','fes_nano_pr_finish','fes_nano_pr_coherent_grant'):
   strong_function(image,hook)
 elif _symbol(image,'fes_nano_pr_prepare',0x12,optional=True):
  raise ValueError('unselected PR shell hooks in firmware')
 return dict(**handoff,contract=checked(profile),symbols=fixed,private_final_scope=private_scope,private_retire_scope=retire_scope,private_retire_tables=retire_tables,build_tag=profile['chain_sha256'][:16],image_sha256=hashlib.sha256(image).hexdigest(),hardware_accepted=False,physical_programming_admission=False)
