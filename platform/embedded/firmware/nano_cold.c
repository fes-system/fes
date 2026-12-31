/* SPDX-License-Identifier: BSD-3-Clause */
#include "nano_cold.h"
#include <stddef.h>
#include <string.h>

static int fail(struct fes_nano_cold *s) { s->failed = 1; s->valid = 0; return -1; }
static int sample(struct fes_nano_cold *s, struct fes_nano_cold_sample *v)
{
    if (s->io.read(s->io.context,FES_COLD_CAUSE,&v->cause) ||
        s->io.read(s->io.context,FES_COLD_PER0,&v->per0) ||
        s->io.read(s->io.context,FES_COLD_BRG,&v->bridge) ||
        s->io.read(s->io.context,FES_COLD_CPUS,&v->cpus) ||
        s->io.read(s->io.context,FES_COLD_RELEASE,&v->release) ||
        s->io.read(s->io.context,FES_COLD_BOOT_KIND,&v->boot_kind)) return -1;
    for (unsigned i=0;i<4;i++)
        if (s->io.read(s->io.context,FES_COLD_CPU0_POWER+i,&v->power[i])) return -1;
    return s->io.read(s->io.context,FES_COLD_PCH_REQUEST,&v->pch_request) ||
        s->io.read(s->io.context,FES_COLD_PCH_STATUS,&v->pch_status) ||
        s->io.read(s->io.context,FES_COLD_BOOT_CONFIG,&v->boot_config);
}
static int parked(const struct fes_nano_cold_sample *v, unsigned core)
{
    if (core!=0 && core!=2) return 0;
    const uint32_t spares=15U^(1U<<core), channel=1U<<(core+1);
    /* SDM fresh entry parks non-boot CPUs. CPUINRESET is not a live bitmap:
     * the executing EL3 primary's bit can remain set. Require independent
     * boot selection, sole CPU power request/ack and untouched spare power
     * controllers as well as their unreleased reset history. Zero PWRSTAT is
     * a reset-default observation, not an invented universal power-off code.
     * Actual MPIDR/EL checks are in the trusted SPL/BL31 adapters. */
    if (((v->boot_config & FES_NANO_COLD_BOOT_CORE)>>10)!=core ||
        (v->cpus & spares)!=spares || (v->release & 15U) ||
        (v->pch_request & FES_NANO_COLD_CPU_CHANNELS)!=channel ||
        (v->pch_status & FES_NANO_COLD_CPU_CHANNELS)!=channel) return 0;
    for (unsigned i=0;i<4;i++) if (i!=core && v->power[i]) return 0;
    return 1;
}
static int parked_with_workers(const struct fes_nano_cold_sample *v, unsigned core, uint32_t workers)
{
    if (!workers) return parked(v, core);
    if ((core!=0 && core!=2) || (workers & ~15U) || (workers & (1U<<core))) return 0;
    const uint32_t allowed=(1U<<core)|workers, spares=15U^allowed, channel=1U<<(core+1);
    const uint32_t worker_channels=(workers<<1) & FES_NANO_COLD_CPU_CHANNELS;
    /* When opt-in worker CPUs have been authorized post-boot, tolerate state
     * changes only for those explicitly recorded worker bits/channels while
     * continuing to fail if any unauthorized spare CPU leaves reset. */
    if (((v->boot_config & FES_NANO_COLD_BOOT_CORE)>>10)!=core ||
        (v->cpus & spares)!=spares || (v->release & (15U & ~workers)) ||
        ((v->pch_request & FES_NANO_COLD_CPU_CHANNELS) & ~worker_channels)!=channel ||
        ((v->pch_status & FES_NANO_COLD_CPU_CHANNELS) & ~worker_channels)!=channel) return 0;
    for (unsigned i=0;i<4;i++) if (!(allowed & (1U<<i)) && v->power[i]) return 0;
    return 1;
}
static int initial(const struct fes_nano_cold_sample *v, unsigned core)
{
    /* Require the SDM's positive boot-kind observation, parked secondary CPUs and
     * any previously open bridge or unused bus master. The reviewed SPL keeps
     * these held from this first sample until BL31. The exact pinned DDR driver
     * defines POR=0, warm=1, cold=2, nCONFIG=3, JTAG=4, RSU=5. Only the four
     * reviewed fresh-entry paths qualify; absence of warm bits alone cannot. */
    return parked(v,core) && !(v->cause & ~FES_NANO_COLD_CAUSE_ALLOWED) &&
        (v->boot_kind==0 || v->boot_kind==2 || v->boot_kind==3 || v->boot_kind==4) &&
        (v->per0 & FES_NANO_COLD_UNUSED) == FES_NANO_COLD_UNUSED &&
        (v->bridge & 15U) == 15U;
}
static int stable_with_workers(const struct fes_nano_cold_sample *a, const struct fes_nano_cold_sample *b,
                               unsigned core, uint32_t workers)
{
    const uint32_t fixed_release=~(15U & workers);
    return parked_with_workers(a,core,workers) && parked_with_workers(b,core,workers) &&
        a->cause == b->cause && a->boot_kind==b->boot_kind &&
        (a->release & fixed_release) == (b->release & fixed_release) &&
        a->boot_config==b->boot_config &&
        (a->bridge & 15U) == (b->bridge & 15U);
}
static int stable(const struct fes_nano_cold_sample *a, const struct fes_nano_cold_sample *b, unsigned core)
{
    return stable_with_workers(a, b, core, 0U);
}
static int io_valid(struct fes_nano_cold_io io)
{ return io.read && io.write && io.barrier && io.wait; }
uint32_t fes_nano_cold_checksum(const struct fes_nano_cold_record *r)
{
    const uint8_t *p = (const uint8_t *)r;
    uint32_t crc = 0xffffffffU;
    for (unsigned i = 0; i < sizeof(*r); i++) {
        uint8_t byte = i >= offsetof(struct fes_nano_cold_record,checksum) &&
            i < offsetof(struct fes_nano_cold_record,checksum)+4 ? 0 : p[i];
        crc ^= byte;
        for (unsigned bit = 0; bit < 8; bit++) crc = (crc >> 1) ^ ((0U-(crc & 1U)) & 0xedb88320U);
    }
    return ~crc;
}
int fes_nano_cold_begin(struct fes_nano_cold *s, struct fes_nano_cold_io io,
                         const uint8_t chain[32], uint64_t owner, uint64_t epoch, unsigned core)
{
    if (!s || s->attempted) return -1;
    s->attempted = 1;
    if (!io_valid(io) || !chain || !owner || !epoch || core > 3) return fail(s);
    s->io = io;
    memset(&s->record,0,sizeof(s->record));
    memset(&s->before,0,sizeof(s->before));
    s->finish_stage=FES_COLD_FINISH_NONE;
    s->sd_clock_before=s->reset_readback=0;
    s->worker_cpu_mask=0;
    s->control_expected=0;s->ddr_expected=0;s->coherent_expected=0;
    struct fes_nano_cold_record *r = &s->record;
    r->magic=FES_NANO_COLD_MAGIC; r->version=FES_NANO_COLD_VERSION; r->size=sizeof(*r); r->core=core;
    r->boot=(struct fes_nano_boot_record){.magic=FES_NANO_BOOT_MAGIC,.version=1,.size=sizeof(r->boot),
        .owner=owner,.epoch=epoch,.history=FES_NANO_BOOT_NEVER_ENABLED,
        .fabric=FES_NANO_FABRIC_ABSENT,.producers=FES_NANO_PRODUCERS_ALL};
    memcpy(r->boot.chain,chain,32);
    if (sample(s,&r->first) || !initial(&r->first,core)) return fail(s);
    return 0;
}
static int idle(struct fes_nano_cold *s, uint32_t *state)
{
    for (unsigned i=0;i<FES_NANO_COLD_POLLS;i++) {
        if (s->io.read(s->io.context,FES_COLD_SD_STATE,state)) return fail(s);
        if (!(*state & FES_NANO_COLD_SD_BUSY)) return 0;
        s->io.wait(s->io.context);
    }
    return fail(s);
}
static int hold(struct fes_nano_cold *s, uint32_t mask)
{
    if (s->io.write(s->io.context,FES_COLD_PER0,mask)) return fail(s);
    (s->io.barrier)(s->io.context);
    if (s->io.read(s->io.context,FES_COLD_PER0,&s->reset_readback) ||
        (s->reset_readback & mask) != mask) return fail(s);
    return 0;
}
int fes_nano_cold_finish(struct fes_nano_cold *s, unsigned entry_verified,
                          struct fes_nano_cold_record *out)
{
    if (!s || !out || !s->attempted || s->failed || s->valid) return -1;
    struct fes_nano_cold_record *r=&s->record;
    s->finish_stage=FES_COLD_FINISH_ENTRY;
    if (entry_verified != 1) return fail(s);
    s->finish_stage=FES_COLD_FINISH_SAMPLE;
    if (sample(s,&s->before)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_INITIAL;
    if (!initial(&s->before,r->core)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_STABLE;
    if (!stable(&r->first,&s->before,r->core)) return fail(s);
    /* The synchronous PIO SPL releases the controller reset, while unused ECC
     * diagnostics stay held by initial(). A held ECC reset is not evidence of
     * controller idle: prove mode, drain and card-clock stop independently. */
    s->finish_stage=FES_COLD_FINISH_SD_RESET;
    if (s->before.per0 & FES_NANO_COLD_SD_RESET) return fail(s);
    s->finish_stage=FES_COLD_FINISH_MODE_READ;
    if (s->io.read(s->io.context,FES_COLD_SD_MODE,&r->sd_mode)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_DMA;
    if (r->sd_mode & 1U) return fail(s);
    s->finish_stage=FES_COLD_FINISH_INT;
    if (s->io.write(s->io.context,FES_COLD_SD_INT,0)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_SIGNAL;
    if (s->io.write(s->io.context,FES_COLD_SD_SIGNAL,0)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_IDLE_BEFORE;
    if (idle(s,&r->sd_before)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_CLOCK_READ;
    if (s->io.read(s->io.context,FES_COLD_SD_CLOCK,&s->sd_clock_before)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_CLOCK_STOP;
    if (s->io.write(s->io.context,FES_COLD_SD_CLOCK,s->sd_clock_before & ~4U)) return fail(s);
    (s->io.barrier)(s->io.context);
    s->finish_stage=FES_COLD_FINISH_IDLE_AFTER;
    if (idle(s,&r->sd_after)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_CLOCK_READBACK;
    if (s->io.read(s->io.context,FES_COLD_SD_CLOCK,&r->sd_clock)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_CLOCK_CHECK;
    if (r->sd_clock & 4U) return fail(s);
    /* The independent idle observation precedes functional and OCP reset. */
    s->finish_stage=FES_COLD_FINISH_FUNCTION_RESET;
    if (hold(s,FES_NANO_MASTER_FUNCTION)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_ALL_RESET;
    if (hold(s,FES_NANO_MASTER_RESET)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_SAMPLE_LAST;
    if (sample(s,&r->last)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_STABLE_LAST;
    if (!stable(&r->first,&r->last,r->core)) return fail(s);
    s->finish_stage=FES_COLD_FINISH_RESET_CHECK;
    if ((r->last.per0 & FES_NANO_MASTER_RESET) != FES_NANO_MASTER_RESET) return fail(s);
    r->flags=FES_NANO_COLD_FLAGS; r->checksum=fes_nano_cold_checksum(r);
    s->finish_stage=FES_COLD_FINISH_COMPLETE;
    s->valid=1; *out=*r;
    return 0;
}
static int released_devices_read(struct fes_nano_cold *s, uint32_t *released,unsigned admission)
{
    if (!s || !released) return -1;
    *released=0;
    if (!s->devices_bound) return 0;
    int (*snapshot)(void *,uint32_t *)=admission ? s->devices.admission_snapshot : s->devices.snapshot;
    if (!snapshot || !s->devices.usb_contained || snapshot(s->devices.context,released)!=1 ||
        (*released & ~(FES_NANO_COLD_USB_RESET|FES_NANO_COLD_SD_RESET)) ||
        ((*released & FES_NANO_COLD_USB_RESET)!=0 &&
         (*released & FES_NANO_COLD_USB_RESET)!=FES_NANO_COLD_USB_RESET)) return -1;
#if defined(FES_NANO_MAC_MENU_SUPPLIER) && FES_NANO_MAC_MENU_SUPPLIER
    uint32_t mac=0;
#if defined(FES_NANO_SD_SHARED) && FES_NANO_SD_SHARED
    if(fes_nano_menu_mac_reset_mask(s,&mac)!=1 || (mac && mac!=0x101U))return -1;
#else
    if(fes_nano_menu_mac_reset_mask(s,&mac)!=1 || (mac && mac!=0x101U) ||
       (mac && (*released&FES_NANO_COLD_SD_RESET)))return -1;
#endif
    *released|=mac;
#endif
    return 0;
}
static int released_devices(struct fes_nano_cold *s, uint32_t *released)
{ return released_devices_read(s,released,0) ? fail(s) : 0; }
static int usb_contained_read(struct fes_nano_cold *s, uint32_t released)
{
    return (released & FES_NANO_COLD_USB_RESET) &&
        (!s || !s->devices_bound || !s->devices.usb_contained ||
         s->devices.usb_contained(s->devices.context)!=1) ? -1 : 0;
}
static int usb_contained(struct fes_nano_cold *s, uint32_t released)
{ return usb_contained_read(s,released) ? fail(s) : 0; }
static int owned_sample(struct fes_nano_cold *s,struct fes_nano_cold_sample *v,unsigned ordered)
{
    if (ordered) (s->io.barrier)(s->io.context);
    int error=sample(s,v);
    if (ordered) (s->io.barrier)(s->io.context);
    return error;
}
static int owned(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch,
    int (*probe)(void *,uint32_t *),void *context,struct fes_nano_cold_observation *observation)
{
    struct fes_nano_cold_sample now;
    if (!s || !s->valid || s->failed || owner!=s->record.boot.owner || epoch!=s->record.boot.epoch) return 0;
    struct fes_nano_cold_sample expected=s->record.last;
    unsigned control=s->control_expected,ddr=s->ddr_expected,coherent=s->coherent_expected,core=s->record.core;
    uint32_t workers=s->worker_cpu_mask;
    if (control > 1 || ddr > 1 || coherent > 1 || (ddr && !control) || (coherent && !ddr)) return fail(s);
    if (control) expected.bridge &= ~FES_NANO_BRIDGES_CONTROL;
    if (ddr) expected.bridge &= ~8U;
    if (coherent) expected.bridge &= ~4U;
    if (s->devices_bound) {
        uint32_t released,after;
        struct fes_nano_cold_sample last;
#if defined(FES_NANO_SD_SHARED) && FES_NANO_SD_SHARED
        if (released_devices(s,&released) ||
#else
        if (released_devices(s,&released) || (released & FES_NANO_COLD_SD_RESET) ||
#endif
            owned_sample(s,&now,probe!=0) || !stable_with_workers(&expected,&now,core,workers) ||
            (now.per0 & FES_NANO_MASTER_RESET)!=(FES_NANO_MASTER_RESET & ~released)) return fail(s);
        if (!probe) {
            if (usb_contained(s,released)) return fail(s);
            return 1;
        }
        uint32_t bits=0;
        int error=probe(context,&bits);
        if (error) {fail(s);return error<0 ? error : -1;}
        if (bits & ~FES_NANO_PRODUCERS_ALL) return fail(s);
        if (usb_contained(s,released) || released_devices(s,&after) || after!=released ||
            owned_sample(s,&last,1) || !stable_with_workers(&now,&last,core,workers) ||
            (last.per0 & FES_NANO_MASTER_RESET)!=(FES_NANO_MASTER_RESET & ~released) ||
            !s->valid || s->failed || owner!=s->record.boot.owner || epoch!=s->record.boot.epoch ||
            s->control_expected!=control || s->ddr_expected!=ddr ||
            s->coherent_expected!=coherent || s->record.core!=core ||
            s->worker_cpu_mask!=workers ||
            now.bridge!=last.bridge || now.per0!=last.per0) return fail(s);
        *observation=(struct fes_nano_cold_observation){last.bridge,last.per0,bits};
        return 1;
    }
    if (sample(s,&now) || !stable_with_workers(&expected,&now,core,workers) ||
        (now.per0 & FES_NANO_MASTER_RESET) != FES_NANO_MASTER_RESET) return fail(s);
    return 1;
}
int fes_nano_cold_owns(void *p,uint64_t owner,uint64_t epoch)
{return owned(p,owner,epoch,0,0,0);}
int fes_nano_cold_snapshot(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch,
    int (*probe)(void *,uint32_t *),void *context,struct fes_nano_cold_observation *observation)
{
    if (!s || !s->devices_bound || !probe || !observation) return -1;
    int status=owned(s,owner,epoch,probe,context,observation);
    return status==1 ? 0 : status<0 ? status : -1;
}
int fes_nano_cold_bind_devices(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch,
                               struct fes_nano_cold_device_ops ops)
{
    if (!s || !s->valid || s->failed || owner!=s->record.boot.owner ||
        epoch!=s->record.boot.epoch || s->devices_attempted) return -1;
    s->devices_attempted=1;
    uint32_t released;
    if (s->control_expected || s->ddr_expected || s->coherent_expected || !ops.snapshot || !ops.usb_contained ||
        !ops.admission_snapshot ||
        fes_nano_cold_owns(s,owner,epoch)!=1 ||
        ops.snapshot(ops.context,&released)!=1 || released) return fail(s);
    s->devices=ops;s->devices_bound=1;
    return fes_nano_cold_owns(s,owner,epoch)==1 ? 0 : -1;
}
int fes_nano_cold_control_target(struct fes_nano_cold *s, uint64_t owner,
                                  uint64_t epoch, unsigned control_open)
{
    /* Internal secure-driver transition, serialized by the owned SiP lock.
     * Validate the old mask before arming the exact new mask. Until hardware
     * reaches that mask the next ownership observation must reject. */
    if (!s || s->ddr_expected || s->coherent_expected || control_open > 1 || control_open == s->control_expected ||
        fes_nano_cold_owns(s,owner,epoch)!=1) return -1;
    s->control_expected=(uint8_t)control_open;
    return 0;
}
int fes_nano_cold_ddr_target(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch)
{
    if (!s || s->control_expected!=1 || s->ddr_expected || s->coherent_expected ||
        fes_nano_cold_owns(s,owner,epoch)!=1) return -1;
    s->ddr_expected=1;
    return 0;
}
int fes_nano_cold_ddr_close_target(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch)
{
    /* The service closes exactly the active control+DDR mask (10), after the
     * independent producer stop. Arm both expected reset bits atomically. */
    if (!s || s->control_expected!=1 || s->ddr_expected!=1 || s->coherent_expected ||
        fes_nano_cold_owns(s,owner,epoch)!=1) return -1;
    s->control_expected=0;s->ddr_expected=0;
    return 0;
}
int fes_nano_cold_coherent_target(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch)
{
    if (!s || s->control_expected!=1 || s->ddr_expected || s->coherent_expected ||
        fes_nano_cold_owns(s,owner,epoch)!=1) return -1;
    s->ddr_expected=1;s->coherent_expected=1;
    return 0;
}
int fes_nano_cold_coherent_close_target(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch)
{
    /* The service closes exactly the active control+DDR+F2SOC mask (14), after
     * the independent producer stop. Arm all expected reset bits atomically. */
    if (!s || s->control_expected!=1 || s->ddr_expected!=1 || s->coherent_expected!=1 ||
        fes_nano_cold_owns(s,owner,epoch)!=1) return -1;
    s->control_expected=0;s->ddr_expected=0;s->coherent_expected=0;
    return 0;
}
static int device_scope(struct fes_nano_cold *s, uint64_t owner,
                           uint64_t epoch, unsigned active, uint32_t mask, unsigned stopped,
                           unsigned check_usb, int (*observe)(void *),void *context)
{
    struct fes_nano_cold_sample first, last;
    if (!s || !s->valid || s->failed || active > 1 ||
        owner != s->record.boot.owner || epoch != s->record.boot.epoch) return -1;
    unsigned control=s->control_expected,ddr=s->ddr_expected,coherent=s->coherent_expected,core=s->record.core;
    uint32_t workers=s->worker_cpu_mask;
    if (s->devices_bound) {
        uint32_t owned,released,after;
        struct fes_nano_cold_sample expected=s->record.last;
        if (s->control_expected>1 || s->ddr_expected>1 || s->coherent_expected>1 ||
            (s->ddr_expected && !s->control_expected) ||
            (s->coherent_expected && !s->ddr_expected) ||
            released_devices(s,&owned)) return fail(s);
        /* Stop's final readback checks the inactive target while the caller's
         * reservation remains active. It grants no reusable inactive lease. */
        released=owned & ~(stopped ? FES_NANO_COLD_USB_RESET : 0U);
        if ((released & mask)!=(active ? mask : 0U) ||
#if !defined(FES_NANO_SD_SHARED) || !FES_NANO_SD_SHARED
            ((s->control_expected || s->ddr_expected || s->coherent_expected) &&
             (mask==FES_NANO_COLD_SD_RESET || (released & FES_NANO_COLD_SD_RESET))) ||
#endif
            0) return fail(s);
        if (s->control_expected) expected.bridge &= ~FES_NANO_BRIDGES_CONTROL;
        if (s->ddr_expected) expected.bridge &= ~8U;
        if (s->coherent_expected) expected.bridge &= ~4U;
        uint32_t per0=FES_NANO_MASTER_RESET & ~released;
        if (owned_sample(s,&first,observe!=0) || !stable_with_workers(&expected,&first,s->record.core,workers) ||
            (first.per0 & FES_NANO_MASTER_RESET)!=per0 ||
            (check_usb && mask==FES_NANO_COLD_SD_RESET && usb_contained(s,released))) return fail(s);
        if (observe) {
            if (observe(context) ||
                released_devices(s,&after) || after!=owned ||
                owned_sample(s,&last,1) || !stable_with_workers(&first,&last,s->record.core,workers) ||
                (last.per0 & FES_NANO_MASTER_RESET)!=per0 ||
                !s->valid || s->failed || owner!=s->record.boot.owner ||
                epoch!=s->record.boot.epoch || s->control_expected!=control ||
                s->ddr_expected!=ddr || s->coherent_expected!=coherent ||
                s->record.core!=core || s->worker_cpu_mask!=workers) return fail(s);
        }
        return 0;
    }
    if (s->control_expected || s->ddr_expected || s->coherent_expected) return -1;
    uint32_t expected = FES_NANO_MASTER_RESET & ~(active ? mask : 0U);
    if (owned_sample(s,&first,observe!=0) || !stable_with_workers(&s->record.last, &first, s->record.core, workers) ||
        (first.per0 & FES_NANO_MASTER_RESET) != expected) return fail(s);
    if (observe) {
        if (observe(context) ||
            owned_sample(s,&last,1) || !stable_with_workers(&first, &last, s->record.core, workers) ||
            (last.per0 & FES_NANO_MASTER_RESET) != expected ||
            !s->valid || s->failed || owner!=s->record.boot.owner ||
            epoch!=s->record.boot.epoch || s->control_expected!=control ||
            s->ddr_expected!=ddr || s->coherent_expected!=coherent ||
            s->record.core!=core || s->worker_cpu_mask!=workers) return fail(s);
    }
    return 0;
}
int fes_nano_cold_sd_scope(struct fes_nano_cold *s, uint64_t owner,
                           uint64_t epoch, unsigned active)
{
    return device_scope(s,owner,epoch,active,FES_NANO_COLD_SD_RESET,0,1,0,0);
}
int fes_nano_cold_sd_gate_scope(struct fes_nano_cold *s, uint64_t owner,
                                uint64_t epoch, unsigned active)
{
    return device_scope(s,owner,epoch,active,FES_NANO_COLD_SD_RESET,0,0,0,0);
}
int fes_nano_cold_usb_scope(struct fes_nano_cold *s, uint64_t owner,
                            uint64_t epoch, unsigned active)
{
    return device_scope(s,owner,epoch,active,FES_NANO_COLD_USB_RESET,0,0,0,0);
}
int fes_nano_cold_usb_check(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch,
                           int (*observe)(void *),void *context)
{
    if (!observe) return -1;
    return device_scope(s,owner,epoch,1,FES_NANO_COLD_USB_RESET,0,0,observe,context);
}
int fes_nano_cold_usb_stopped(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch)
{
    return device_scope(s,owner,epoch,0,FES_NANO_COLD_USB_RESET,1,0,0,0);
}
int fes_nano_cold_consume(struct fes_nano_cold *s, const struct fes_nano_cold_record *r,
                           struct fes_nano_cold_io io, const uint8_t chain[32], uint64_t owner)
{
    if (!s || s->attempted) return -1;
    s->attempted=1;
    if (!r || !io_valid(io) || !chain || r->magic!=FES_NANO_COLD_MAGIC || r->version!=FES_NANO_COLD_VERSION ||
        r->size!=sizeof(*r) || r->checksum!=fes_nano_cold_checksum(r) || r->flags!=FES_NANO_COLD_FLAGS ||
        r->boot.owner!=owner || !r->boot.epoch || memcmp(r->boot.chain,chain,32) ||
        r->boot.magic!=FES_NANO_BOOT_MAGIC || r->boot.version!=1 || r->boot.size!=sizeof(r->boot) ||
        r->boot.reserved || r->boot.reserved_end || r->boot.history!=FES_NANO_BOOT_NEVER_ENABLED ||
        r->boot.fabric!=FES_NANO_FABRIC_ABSENT || r->boot.producers!=FES_NANO_PRODUCERS_ALL ||
        !initial(&r->first,r->core) || !stable(&r->first,&r->last,r->core) ||
        (r->last.per0 & FES_NANO_MASTER_RESET)!=FES_NANO_MASTER_RESET ||
        (r->sd_before & FES_NANO_COLD_SD_BUSY) || (r->sd_after & FES_NANO_COLD_SD_BUSY) ||
        (r->sd_mode & 1U) || (r->sd_clock & 4U)) return fail(s);
    s->io=io; s->record=*r; s->valid=1; s->worker_cpu_mask=0;
    s->control_expected=0;s->ddr_expected=0;s->coherent_expected=0;
    return fes_nano_cold_owns(s,owner,r->boot.epoch)==1 ? 0 : fail(s);
}
int fes_nano_cold_allow_worker_cpu(struct fes_nano_cold *s,uint64_t owner,uint64_t epoch,unsigned cpu)
{
    if (!s || !s->valid || s->failed || !owner || !epoch ||
        owner!=s->record.boot.owner || epoch!=s->record.boot.epoch ||
        cpu > 3 || cpu == s->record.core) return -1;
    struct fes_nano_cold_sample expected=s->record.last,now;
    unsigned control=s->control_expected,ddr=s->ddr_expected,coherent=s->coherent_expected,core=s->record.core;
    uint32_t workers=s->worker_cpu_mask,released;
    if (control>1 || ddr>1 || coherent>1 || (ddr && !control) || (coherent && !ddr)) return -1;
    if (control) expected.bridge&=~FES_NANO_BRIDGES_CONTROL;
    if (ddr) expected.bridge&=~8U;
    if (coherent) expected.bridge&=~4U;
    /* CPU_ON is an admission decision, so an unavailable or mismatched
     * observation denies this target without retiring the cold owner. Device
     * releases are trusted cached policy; PER0 is checked against that exact
     * state, while stable_with_workers checks CPU reset, power and PCH state. */
    if (released_devices_read(s,&released,1) ||
        sample(s,&now) || !stable_with_workers(&expected,&now,core,workers) ||
        (now.per0 & FES_NANO_MASTER_RESET)!=(FES_NANO_MASTER_RESET & ~released)) return -1;
    s->worker_cpu_mask|=(1U<<cpu);
    (s->io.barrier)(s->io.context);
    return 0;
}
int fes_nano_cold_worker_cpu_authorized(const struct fes_nano_cold *s, unsigned cpu)
{
    return s && s->valid && !s->failed && cpu < 4 && cpu != s->record.core &&
        ((s->worker_cpu_mask & (1U<<cpu)) != 0);
}
int fes_nano_cold_quiesce(void *p, uint32_t producers)
{
    struct fes_nano_cold *s=p;
    if (!s || producers!=FES_NANO_PRODUCERS_ALL) return -1;
    /* The old all-master stop receipt is stronger than composed ownership.
     * Do not publish it for a running USB controller. A future composed master
     * policy must supply its own explicit producer/stop semantics. */
    uint32_t released;
    if (s->devices_bound && (released_devices(s,&released) || released)) return fail(s);
    /* A secure read-only control transaction starts no new producer. All data
     * bridges, other CPUs and peripheral masters retain their cold containment.
     * This supplies no active-device/fabric drain or acknowledgement. */
    return fes_nano_cold_owns(s,s->record.boot.owner,s->record.boot.epoch)==1 ? 0 : fail(s);
}
int fes_nano_cold_quiescent(void *p, uint32_t *producers)
{
    if (!producers || fes_nano_cold_quiesce(p,FES_NANO_PRODUCERS_ALL)) return -1;
    *producers=FES_NANO_PRODUCERS_ALL;
    return 0;
}
