// SPDX-License-Identifier: MIT
// Adapter from pc386::AtapiReference to Bochs's ATA/ATAPI controller on the
// secondary IDE channel (170h-177h, 376h, IRQ 15).
#include "atapi_reference.h"

#include "bochs.h"
#include "iodev/iodev.h"
#include "pc_system.h"
#include "gui/gui.h"
#include "iodev/hdimage/hdimage.h"
#include "iodev/hdimage/cdrom.h"
#define private public
#include "iodev/harddrv.h"
#undef private

#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <stdexcept>
#include <string>

extern bx_hard_drive_c *theHardDrive;

namespace {

std::string format_msg(const char *fmt, va_list ap) {
    char buffer[512];
    std::vsnprintf(buffer, sizeof buffer, fmt, ap);
    return buffer;
}

struct Panic : std::runtime_error {
    using std::runtime_error::runtime_error;
};

class Pic : public bx_pic_stub_c {
public:
    bool irq15 = false;
    void raise_irq(unsigned irq, Bit8u) override { if (irq == 15) irq15 = true; }
    void lower_irq(unsigned irq, Bit8u) override { if (irq == 15) irq15 = false; }
};

class Cmos : public bx_cmos_stub_c {};

Pic reference_pic;
Cmos reference_cmos;

class Parameters : public bx_simulator_interface_c {
public:
    bx_param_c *get_param(const char *, bx_param_c * = nullptr) override { return &dummy_list(); }
    bx_param_enum_c *get_param_enum(const char *, bx_param_c * = nullptr) override { return &dummy_status(); }
    bx_param_string_c *get_param_string(const char *, bx_param_c * = nullptr) override { return &dummy_path(); }
    int register_runtime_config_handler(void *, rt_conf_handler_t) override { return 0; }
    void unregister_runtime_config_handler(int) override {}

    static bx_list_c &dummy_list() {
        static bx_list_c list(nullptr, "dummy", "Dummy");
        return list;
    }

private:
    static bx_param_enum_c &dummy_status() {
        static const char *kStatusChoices[] = {"ejected", "inserted", nullptr};
        static bx_param_enum_c status(nullptr, "status", "Status", "", kStatusChoices, 0);
        return status;
    }
    static bx_param_string_c &dummy_path() {
        static bx_param_string_c path(nullptr, "path", "Path", "", "", BX_PATHNAME_LEN);
        return path;
    }
};
Parameters reference_parameters;

struct Timer {
    bool active = false;
    Bit64u deadline = 0;
    Bit32u param = 0;
} reference_timer;
Bit64u reference_usec = 0;

}  // namespace

// ---- Platform objects harddrv.cc and cdrom.cc link against -----------------

static logfunctions reference_log;
logfunctions *genlog = &reference_log;
logfunctions *pluginlog = &reference_log;
logfunctions *siminterface_log = &reference_log;
bx_simulator_interface_c *SIM = &reference_parameters;
bx_devices_c bx_devices;
bx_pc_system_c bx_pc_system;
bx_gui_c *bx_gui = nullptr;
bx_list_c *root_param = nullptr;
int bx_gui_c::register_statusitem(const char *, bool) { return -1; }
void bx_gui_c::statusbar_setitem(int, bool, bool) {}
void bx_gui_c::update_drive_status_buttons() {}
bx_hdimage_ctl_c::bx_hdimage_ctl_c() {}
device_image_t *bx_hdimage_ctl_c::init_image(const char *, Bit64u, const char *) { return nullptr; }
cdrom_base_c *bx_hdimage_ctl_c::init_cdrom(const char *dev) { return new cdrom_base_c(dev); }
bx_hdimage_ctl_c bx_hdimage_ctl;
void pluginRegisterDeviceDevmodel(plugin_t *, Bit16u, bx_devmodel_c *, const char *) {}
bool pluginDevicePresent(const char *, bool) { return false; }
bool bx_user_quit = false;
void bx_exit(int) { throw Panic("Bochs called bx_exit"); }

logfunctions::logfunctions() : name(nullptr), prefix(nullptr), logio(nullptr) {}
logfunctions::logfunctions(iofunctions *) : logfunctions() {}
logfunctions::~logfunctions() {}
void logfunctions::put(const char *) {}
void logfunctions::put(const char *, const char *) {}
void logfunctions::ldebug(const char *, ...) {}
void logfunctions::info(const char *, ...) {}
void logfunctions::lwarn(const char *, ...) {}
void logfunctions::error(const char *, ...) {}
void logfunctions::panic(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); std::string message = format_msg(fmt, ap); va_end(ap);
    throw Panic(message);
}
void logfunctions::fatal1(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); std::string message = format_msg(fmt, ap); va_end(ap);
    throw Panic(message);
}

bx_pc_system_c::bx_pc_system_c() {}
int bx_pc_system_c::Reset(unsigned) { return 0; }
int bx_pc_system_c::register_timer(void *, bx_timer_handler_t, Bit32u, bool, bool, const char *) { return 0; }
void bx_pc_system_c::setTimerParam(unsigned handle, Bit32u param) {
    reference_timer.param = param;
    if (handle < BX_MAX_TIMERS) timer[handle].param = param;
}
void bx_pc_system_c::activate_timer(unsigned, Bit32u useconds, bool) {
    reference_timer.active = true;
    reference_timer.deadline = reference_usec + (useconds ? useconds : 1000);
}
void bx_pc_system_c::deactivate_timer(unsigned) { reference_timer.active = false; }
Bit64u bx_pc_system_c::time_usec() { return reference_usec; }

bx_devices_c::bx_devices_c() {
    init_stubs();
    pluginPicDevice = &reference_pic;
    pluginCmosDevice = &reference_cmos;
}
bx_devices_c::~bx_devices_c() {}
void bx_devices_c::init_stubs() {
    pluginCmosDevice = &stubCmos;
    pluginDmaDevice = &stubDma;
    pluginHardDrive = &stubHardDrive;
    pluginPicDevice = &stubPic;
    pluginPitDevice = &stubPit;
    pluginSpeaker = &stubSpeaker;
    pluginVgaDevice = &stubVga;
#if BX_SUPPORT_IODEBUG
    pluginIODebug = &stubIODebug;
#endif
#if BX_SUPPORT_GAMEPORT
    pluginGameport = &stubGameport;
#endif
    pluginExtFpuIRQ = &stubExtFpuIRQ;
}
bool bx_devices_c::register_io_read_handler(void *, bx_read_handler_t, Bit32u, const char *, Bit8u) { return true; }
bool bx_devices_c::register_io_write_handler(void *, bx_write_handler_t, Bit32u, const char *, Bit8u) { return true; }
bool bx_devices_c::register_irq(unsigned, const char *) { return true; }

namespace {

class Reference final : public pc386::AtapiReference {
public:
    ~Reference() override { cleanup(); }

    void power_on(bool present) override {
        cleanup();
        root_param = &Parameters::dummy_list();
        theHardDrive = new bx_hard_drive_c();
        for (Bit8u c = 0; c < BX_MAX_ATA_CHANNEL; ++c) {
            theHardDrive->channels[c].ioaddr1 = 0;
            theHardDrive->channels[c].ioaddr2 = 0;
            theHardDrive->channels[c].irq = 0;
            theHardDrive->channels[c].drive_select = 0;
            for (Bit8u d = 0; d < 2; ++d) {
                auto &drv = theHardDrive->channels[c].drives[d];
                auto &ctl = drv.controller;
                std::memset(&ctl, 0, sizeof ctl);
                ctl.status.drive_ready = 1;
                ctl.status.seek_complete = 1;
                ctl.error_register = 0x01;
                ctl.sector_count = 1;
                ctl.sector_no = 1;
                drv.device_type = IDE_NONE;
                drv.identify_set = 0;
                drv.seek_timer_index = BX_NULL_TIMER_HANDLE;
            }
        }
        theHardDrive->channels[1].ioaddr1 = 0x170;
        theHardDrive->channels[1].ioaddr2 = 0x370;
        theHardDrive->channels[1].irq = 15;
        if (present) {
            auto &drv = theHardDrive->channels[1].drives[0];
            drv.device_type = IDE_CDROM;
            drv.identify_set = 0;
            drv.device_num = 49;
            std::snprintf((char *)drv.model_no, sizeof drv.model_no, "FES pc386 ATAPI CD-ROM                  ");
            drv.sense.sense_key = SENSE_NONE;
            drv.sense.asc = 0;
            drv.sense.ascq = 0;
            drv.status_changed = 0;
            drv.cdrom.ready = 0;
            drv.cdrom.locked = 0;
            drv.cdrom.cd = new cdrom_base_c(nullptr);
            drv.controller.buffer_total_size = 2352;
            drv.controller.buffer = new Bit8u[2356];
            std::memset(drv.controller.buffer, 0, 2356);
            drv.seek_timer_index = 0;
        }
        reference_timer = Timer{};
        reference_timer.param = (1u << 1) | 0u;
        bx_pc_system.setTimerParam(0, reference_timer.param);
        reference_pic.irq15 = false;
        panic_.clear();
        guard([] { theHardDrive->reset(BX_RESET_HARDWARE); });
        reference_pic.irq15 = false;
    }

    void hardware_reset() override {
        guard([] { theHardDrive->reset(BX_RESET_HARDWARE); });
        reference_pic.irq15 = false;
    }

    void out8(uint16_t port, uint8_t value) override {
        guard([&] { bx_hard_drive_c::write_handler(theHardDrive, port, value, 1); });
    }

    void out16(uint16_t port, uint16_t value) override {
        guard([&] { bx_hard_drive_c::write_handler(theHardDrive, port, value, 2); });
    }

    uint8_t in8(uint16_t port) override {
        Bit32u value = 0xff;
        guard([&] { value = bx_hard_drive_c::read_handler(theHardDrive, port, 1); });
        return uint8_t(value);
    }

    uint16_t in16(uint16_t port) override {
        Bit32u value = 0xffff;
        guard([&] { value = bx_hard_drive_c::read_handler(theHardDrive, port, 2); });
        return uint16_t(value);
    }

    bool irq() const override { return reference_pic.irq15; }

    void advance_us(uint64_t us) override {
        reference_usec += us;
        if (reference_timer.active && reference_usec >= reference_timer.deadline) {
            reference_timer.active = false;
            guard([] { bx_hard_drive_c::seek_timer_handler(theHardDrive); });
        }
    }

    void insert(const std::string &iso_path, bool unit_attention) override {
        if (!theHardDrive) return;
        auto &drv = theHardDrive->channels[1].drives[0];
        if (drv.device_type != IDE_CDROM || !drv.cdrom.cd) return;
        drv.cdrom.cd->eject_cdrom();
        if (!drv.cdrom.cd->insert_cdrom(iso_path.c_str())) {
            throw std::runtime_error("Bochs cdrom_base_c cannot open " + iso_path);
        }
        drv.cdrom.ready = 1;
        Bit32u cap = drv.cdrom.cd->capacity();
        drv.cdrom.max_lba = cap > 0 ? (cap - 1) : 0;
        drv.cdrom.curr_lba = drv.cdrom.max_lba;
        drv.status_changed = unit_attention ? -1 : 0;
    }

    void eject() override {
        if (!theHardDrive) return;
        auto &drv = theHardDrive->channels[1].drives[0];
        if (drv.device_type != IDE_CDROM || !drv.cdrom.cd) return;
        drv.cdrom.cd->eject_cdrom();
        drv.cdrom.ready = 0;
        drv.status_changed = 1;
    }

    const std::string &panic() const override { return panic_; }

private:
    void cleanup() {
        if (!theHardDrive) return;
        for (Bit8u c = 0; c < BX_MAX_ATA_CHANNEL; ++c) {
            for (Bit8u d = 0; d < 2; ++d) {
                auto &drv = theHardDrive->channels[c].drives[d];
                if (drv.cdrom.cd) {
                    drv.cdrom.cd->eject_cdrom();
                    delete drv.cdrom.cd;
                    drv.cdrom.cd = nullptr;
                }
                delete[] drv.controller.buffer;
                drv.controller.buffer = nullptr;
            }
        }
        theHardDrive = nullptr;
    }

    template <typename F> void guard(F &&f) {
        if (!panic_.empty()) return;
        try { f(); } catch (const Panic &e) { panic_ = e.what(); }
    }

    std::string panic_;
};

}  // namespace

std::unique_ptr<pc386::AtapiReference> pc386::make_atapi_reference() { return std::make_unique<Reference>(); }
