// SPDX-License-Identifier: MIT
// ATAPI CD-ROM controller replay (docs/design/pc386-removable-media.md):
// pc386_atapi + AtapiCdWindowService against Bochs's iodev/harddrv.cc
// (atapi_reference).
//
// Usage: atapi_replay_tb [--dir PATH] [--case NAME] --divergent NAME,NAME,...
#include "Vpc386_atapi.h"
#include "atapi_reference.h"
#include "native/atapi_cd.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"
#include "verilated.h"

#include <algorithm>
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <functional>
#include <memory>
#include <set>
#include <sstream>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

double sc_time_stamp() { return 0; }

namespace {

using namespace mister::native;
using namespace mister::native::generated;

constexpr uint32_t WINDOW_BASE = 0x30000000u;
constexpr uint32_t CTL_WORD = (WINDOW_BASE + FesPc386AtapiCdControlOffset) >> 3;
constexpr uint32_t RING_REL = FesPc386AtapiCdRingOffset - FesPc386AtapiCdControlOffset;

std::string strf(const char *fmt, ...) {
    char buffer[1024];
    va_list ap; va_start(ap, fmt); std::vsnprintf(buffer, sizeof buffer, fmt, ap); va_end(ap);
    return buffer;
}

uint32_t crc32(const uint8_t *data, size_t length) {
    uint32_t crc = 0xffffffffu;
    for (size_t i = 0; i < length; ++i) {
        crc ^= data[i];
        for (int bit = 0; bit < 8; ++bit) crc = (crc >> 1) ^ (0xedb88320u & -(crc & 1));
    }
    return ~crc;
}

std::vector<uint8_t> make_iso(uint32_t sectors) {
    std::vector<uint8_t> iso(size_t(sectors) * 2048u, 0);
    for (uint32_t lba = 0; lba < sectors; ++lba) {
        for (size_t i = 0; i < 2048u; ++i) {
            iso[size_t(lba) * 2048u + i] = uint8_t((lba * 37u + i * 11u + (i >> 8) * 3u + 0x5au) & 0xffu);
        }
    }
    return iso;
}

// ---- pc386_atapi + AtapiCdWindowService in DDR window --------------------
class Rtl final : public pc386::AtapiReference {
public:
    Rtl() : top(new Vpc386_atapi), window(AtapiCdWindowService::kRequiredRegionBytes, 0) {}

    void power_on(bool p) override {
        present_ = p;
        svc_.device().EjectDisc();
        svc_.Init(window.data(), window.size());
        top->present = p ? 1 : 0;
        top->hold = 0;
        top->access = 0;
        top->write = 0;
        top->word = 0;
        top->command_block = 1;
        top->reg_addr = 0;
        top->wdata = 0;
        top->mem_waitrequest = 0;
        top->mem_readdatavalid = 0;
        top->mem_readdata = 0;
        pending_rvalid_ = false;
        pending_rdata_ = 0;
        hardware_reset();
    }

    void hardware_reset() override {
        top->reset = 1;
        for (int i = 0; i < 8; ++i) tick();
        top->reset = 0;
        tick();
    }

    void out8(uint16_t port, uint8_t value) override {
        bool cmd = false;
        uint8_t reg = 0;
        if (!decode(port, &cmd, &reg)) return;
        top->access = 1; top->write = 1; top->word = 0;
        top->command_block = cmd ? 1 : 0;
        top->reg_addr = reg;
        top->wdata = value;
        tick();
        top->access = 0; top->write = 0;
        tick();
    }

    void out16(uint16_t port, uint16_t value) override {
        bool cmd = false;
        uint8_t reg = 0;
        if (!decode(port, &cmd, &reg)) return;
        top->access = 1; top->write = 1; top->word = 1;
        top->command_block = cmd ? 1 : 0;
        top->reg_addr = reg;
        top->wdata = value;
        tick();
        top->access = 0; top->write = 0;
        tick();
    }

    uint8_t in8(uint16_t port) override {
        bool cmd = false;
        uint8_t reg = 0;
        if (!decode(port, &cmd, &reg)) return 0xff;
        top->access = 1; top->write = 0; top->word = 0;
        top->command_block = cmd ? 1 : 0;
        top->reg_addr = reg;
        top->eval();
        uint8_t v = uint8_t(top->rdata & 0xffu);
        tick();
        top->access = 0;
        tick();
        return v;
    }

    uint16_t in16(uint16_t port) override {
        bool cmd = false;
        uint8_t reg = 0;
        if (!decode(port, &cmd, &reg)) return 0xffff;
        top->access = 1; top->write = 0; top->word = 1;
        top->command_block = cmd ? 1 : 0;
        top->reg_addr = reg;
        top->eval();
        uint16_t v = uint16_t(top->rdata);
        tick();
        top->access = 0;
        tick();
        return v;
    }

    bool irq() const override { return top->irq15; }

    void advance_us(uint64_t us) override {
        for (uint64_t i = 0; i < us; ++i) tick();
    }

    void insert(const std::string &iso_path, bool unit_attention) override {
        std::unique_ptr<AtapiCdDisc> disc;
        std::string err;
        if (!AtapiCdDisc::OpenFile(iso_path, &disc, &err)) {
            throw std::runtime_error("Rtl cannot open " + iso_path + ": " + err);
        }
        svc_.device().InsertDisc(std::move(disc));
        if (!unit_attention) {
            uint8_t tur[12] = {0};
            svc_.device().ExecutePacket(tur);
        }
        svc_.UpdateHostStatus(window.data(), window.size());
    }

    void eject() override {
        svc_.device().EjectDisc();
        svc_.UpdateHostStatus(window.data(), window.size());
    }

    const std::string &panic() const override { return none_; }

    AtapiCdWindowService &service() { return svc_; }
    std::vector<uint8_t> &win() { return window; }
    void step(int n = 1) { for (int i = 0; i < n; ++i) tick(); }
    bool busy_signal() const { return top->busy_out; }

private:
    static bool decode(uint16_t port, bool *cmd, uint8_t *reg) {
        if (port >= 0x170 && port <= 0x177) {
            *cmd = true;
            *reg = uint8_t(port - 0x170);
            return true;
        }
        if (port == 0x376) {
            *cmd = false;
            *reg = 6;
            return true;
        }
        return false;
    }

    void tick() {
        top->mem_readdatavalid = pending_rvalid_ ? 1 : 0;
        top->mem_readdata = pending_rdata_;
        top->clk = 0;
        top->eval();

        const bool do_read = top->mem_read && !top->mem_waitrequest;
        const bool do_write = top->mem_write && !top->mem_waitrequest;
        const uint32_t addr = top->mem_address;

        pending_rvalid_ = false;
        pending_rdata_ = 0;
        if (do_write && addr >= CTL_WORD) {
            const size_t off = size_t(addr - CTL_WORD) * 8u;
            if (off + 8u <= window.size()) {
                const uint64_t wd = top->mem_writedata;
                const uint8_t be = top->mem_byteenable;
                for (int lane = 0; lane < 8; ++lane) {
                    if (be & (1u << lane)) {
                        window[off + size_t(lane)] = uint8_t((wd >> (8 * lane)) & 0xffu);
                    }
                }
            }
        }
        if (do_read && addr >= CTL_WORD) {
            const size_t off = size_t(addr - CTL_WORD) * 8u;
            if (off + 8u <= window.size()) {
                std::memcpy(&pending_rdata_, window.data() + off, 8);
                pending_rvalid_ = true;
            }
        }

        if (do_write || (poll_div_++ & 15) == 0) {
            svc_.Poll(window.data(), window.size());
        }

        top->clk = 1;
        top->eval();
        ++clocks_;
    }

    std::unique_ptr<Vpc386_atapi> top;
    AtapiCdWindowService svc_;
    std::vector<uint8_t> window;
    bool present_ = false;
    bool pending_rvalid_ = false;
    uint64_t pending_rdata_ = 0;
    uint64_t clocks_ = 0;
    uint32_t poll_div_ = 0;
    std::string none_;
};

// ---- Helper routines speaking the ATAPI register interface ---------------

struct Outcome {
    std::vector<std::string> log;
    bool failed = false;
};

uint8_t wait_not_busy(pc386::AtapiReference &m, int max_iters = 150000) {
    for (int i = 0; i < max_iters; ++i) {
        uint8_t st = m.in8(0x376);
        if ((st & 0x80) == 0) return st;
        m.advance_us(1);
    }
    return m.in8(0x376);
}

void log_regs(pc386::AtapiReference &m, Outcome &o, const char *label) {
    uint8_t astat = m.in8(0x376);
    bool irq_before = m.irq();
    uint8_t st = m.in8(0x177);
    bool irq_after = m.irq();
    uint8_t err = m.in8(0x171);
    uint8_t sc = m.in8(0x172);
    uint8_t sn = m.in8(0x173);
    uint8_t cl = m.in8(0x174);
    uint8_t ch = m.in8(0x175);
    uint8_t dh = m.in8(0x176);
    o.log.push_back(strf("%s astat=%02x st=%02x err=%02x sc=%02x sn=%02x cl=%02x ch=%02x dh=%02x irq=%d->%d",
                         label, astat, st, err, sc, sn, cl, ch, dh, irq_before ? 1 : 0, irq_after ? 1 : 0));
}

bool send_packet_and_xfer(pc386::AtapiReference &m, const uint8_t cdb[12], uint16_t bcl,
                          std::vector<uint8_t> *data_in, const std::vector<uint8_t> *data_out,
                          Outcome &o, const char *tag) {
    wait_not_busy(m);
    m.out8(0x176, 0xa0);
    m.out8(0x171, 0x00);
    m.out8(0x174, uint8_t(bcl & 0xff));
    m.out8(0x175, uint8_t(bcl >> 8));
    m.out8(0x177, 0xa0);

    uint8_t st = wait_not_busy(m);
    uint8_t sc = m.in8(0x172);
    if ((st & 0x08) == 0 || (sc & 0x03) != 0x01) {
        o.log.push_back(strf("%s pkt_wait_fail st=%02x sc=%02x err=%02x", tag, st, sc, m.in8(0x171)));
        return false;
    }

    for (int i = 0; i < 6; ++i) {
        uint16_t w = uint16_t(cdb[i * 2]) | (uint16_t(cdb[i * 2 + 1]) << 8);
        m.out16(0x170, w);
    }

    size_t out_off = 0;
    int chunk_idx = 0;
    while (true) {
        st = wait_not_busy(m);
        bool irq = m.irq();
        uint8_t st_clr = m.in8(0x177);
        sc = m.in8(0x172);
        if ((st_clr & 0x08) == 0) {
            o.log.push_back(strf("%s end st=%02x err=%02x sc=%02x irq=%d->%d",
                                 tag, st_clr, m.in8(0x171), sc, irq ? 1 : 0, m.irq() ? 1 : 0));
            return (st_clr & 0x01) == 0;
        }
        uint16_t bc = uint16_t(m.in8(0x174)) | (uint16_t(m.in8(0x175)) << 8);
        o.log.push_back(strf("%s drq[%d] st=%02x sc=%02x bc=%u irq=%d",
                             tag, chunk_idx++, st_clr, sc, bc, irq ? 1 : 0));
        uint16_t words = uint16_t((uint32_t(bc) + 1u) >> 1);
        if (sc & 0x02) { // Data In (I/O=1)
            for (uint16_t w = 0; w < words; ++w) {
                uint16_t v = m.in16(0x170);
                if (data_in) {
                    data_in->push_back(uint8_t(v & 0xff));
                    if (w + 1 < words || (bc & 1) == 0) {
                        data_in->push_back(uint8_t(v >> 8));
                    }
                }
            }
        } else { // Data Out (I/O=0)
            for (uint16_t w = 0; w < words; ++w) {
                uint16_t v = 0;
                if (data_out && out_off < data_out->size()) v |= (*data_out)[out_off];
                ++out_off;
                if (data_out && out_off < data_out->size()) v |= uint16_t((*data_out)[out_off]) << 8;
                ++out_off;
                m.out16(0x170, v);
            }
        }
    }
}

void log_bytes(Outcome &o, const char *label, const std::vector<uint8_t> &buf) {
    o.log.push_back(strf("%s len=%zu crc=%08x", label, buf.size(), crc32(buf.data(), buf.size())));
}

// ---- Test cases ----------------------------------------------------------

struct Case {
    std::string name;
    bool rtl_only = false;
    std::function<void(pc386::AtapiReference &, const std::string &iso_path, Outcome &)> fn;
};

std::vector<Case> make_cases() {
    std::vector<Case> cases;

    cases.push_back({"absent_drive", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(false);
        log_regs(m, o, "absent");
    }});

    cases.push_back({"power_on_and_srst_signature", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(true);
        log_regs(m, o, "poweron");
        m.out8(0x376, 0x04);
        m.advance_us(10);
        m.out8(0x376, 0x00);
        wait_not_busy(m);
        log_regs(m, o, "srst");
    }});

    cases.push_back({"device_reset_and_diag", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(true);
        m.out8(0x176, 0xa0);
        m.out8(0x177, 0x08);
        wait_not_busy(m);
        log_regs(m, o, "devrst");
        m.out8(0x177, 0x90);
        wait_not_busy(m);
        log_regs(m, o, "diag");
    }});

    cases.push_back({"identify_device_ec_abort", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(true);
        m.out8(0x176, 0xa0);
        m.out8(0x177, 0xec);
        wait_not_busy(m);
        log_regs(m, o, "ec");
    }});

    cases.push_back({"identify_packet_a1", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(true);
        m.out8(0x176, 0xa0);
        m.out8(0x177, 0xa1);
        wait_not_busy(m);
        uint8_t st = m.in8(0x177);
        o.log.push_back(strf("a1 st=%02x err=%02x drq=%d irq_after_st=%d",
                             st, m.in8(0x171), (st & 8) ? 1 : 0, m.irq() ? 1 : 0));
        std::vector<uint16_t> words(256);
        for (int i = 0; i < 256; ++i) words[i] = m.in16(0x170);
        o.log.push_back(strf("a1 w0=%04x w49=%04x w80=%04x end_st=%02x",
                             words[0], words[49], words[80], m.in8(0x177)));
    }});

    cases.push_back({"set_features_and_idle", false, [](pc386::AtapiReference &m, const std::string &, Outcome &o) {
        m.power_on(true);
        m.out8(0x176, 0xa0);
        m.out8(0x171, 0x03);
        m.out8(0x172, 0x08); // PIO mode 0
        m.out8(0x177, 0xef);
        wait_not_busy(m);
        log_regs(m, o, "ef_pio");

        m.out8(0x171, 0x77);
        m.out8(0x177, 0xef);
        wait_not_busy(m);
        log_regs(m, o, "ef_bad");

        m.out8(0x177, 0xe1); // IDLE IMMEDIATE
        wait_not_busy(m);
        log_regs(m, o, "idle");
    }});

    cases.push_back({"empty_tray_and_unit_attention", false, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        m.power_on(true);
        uint8_t tur[12] = {0};
        send_packet_and_xfer(m, tur, 2048, nullptr, nullptr, o, "tur_empty");

        std::vector<uint8_t> rs;
        uint8_t reqs[12] = {0x03, 0, 0, 0, 18, 0};
        send_packet_and_xfer(m, reqs, 2048, &rs, nullptr, o, "rs_empty");
        if (rs.size() >= 14) {
            o.log.push_back(strf("rs_empty key=%02x asc=%02x ascq=%02x", rs[2] & 0x0f, rs[12], rs[13]));
        }

        m.insert(iso, true);
        send_packet_and_xfer(m, tur, 2048, nullptr, nullptr, o, "tur_ua");
        rs.clear();
        send_packet_and_xfer(m, reqs, 2048, &rs, nullptr, o, "rs_ua");
        if (rs.size() >= 14) {
            o.log.push_back(strf("rs_ua key=%02x asc=%02x ascq=%02x", rs[2] & 0x0f, rs[12], rs[13]));
        }

        send_packet_and_xfer(m, tur, 2048, nullptr, nullptr, o, "tur_ready");
    }});

    cases.push_back({"inquiry_and_read_capacity", false, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        m.power_on(true);
        m.insert(iso, false);
        std::vector<uint8_t> inq_buf;
        uint8_t inq[12] = {0x12, 0, 0, 0, 36, 0};
        send_packet_and_xfer(m, inq, 2048, &inq_buf, nullptr, o, "inq");
        if (inq_buf.size() >= 5) {
            o.log.push_back(strf("inq p0=%02x p1=%02x p3=%02x len=%zu",
                                 inq_buf[0], inq_buf[1], inq_buf[3], inq_buf.size()));
        }
        std::vector<uint8_t> cap_buf;
        uint8_t cap[12] = {0x25};
        send_packet_and_xfer(m, cap, 2048, &cap_buf, nullptr, o, "cap");
        log_bytes(o, "cap_bytes", cap_buf);
    }});

    cases.push_back({"rtl_inquiry_sub8_bcl", true, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        auto &rtl = dynamic_cast<Rtl &>(m);
        rtl.power_on(true);
        rtl.insert(iso, false);
        const uint8_t inq[12] = {0x12, 0, 0, 0, 36, 0};
        const auto exp36 = rtl.service().device().ExecutePacket(inq).data_in;
        std::vector<uint8_t> inq6;
        if (!send_packet_and_xfer(rtl, inq, 6, &inq6, nullptr, o, "inq_bcl6") || inq6 != exp36) {
            o.failed = true;
            o.log.push_back("CHECK FAIL INQUIRY bcl=6 payload mismatch");
            return;
        }
        std::vector<uint8_t> inq1;
        if (!send_packet_and_xfer(rtl, inq, 1, &inq1, nullptr, o, "inq_bcl1") || inq1 != exp36) {
            o.failed = true;
            o.log.push_back("CHECK FAIL INQUIRY bcl=1 payload mismatch");
            return;
        }
        const uint8_t inq35_cdb[12] = {0x12, 0, 0, 0, 35, 0};
        const auto exp35 = rtl.service().device().ExecutePacket(inq35_cdb).data_in;
        std::vector<uint8_t> inq2_odd;
        if (!send_packet_and_xfer(rtl, inq35_cdb, 2, &inq2_odd, nullptr, o, "inq_bcl2") || inq2_odd != exp35) {
            o.failed = true;
            o.log.push_back("CHECK FAIL INQUIRY alloc=35 bcl=2 payload mismatch");
            return;
        }
        const uint8_t rd_cdb[12] = {0x28, 0, 0, 0, 0, 3, 0, 0, 1, 0};
        const auto exp_rd = rtl.service().device().ExecutePacket(rd_cdb).data_in;
        std::vector<uint8_t> rd6;
        if (!send_packet_and_xfer(rtl, rd_cdb, 6, &rd6, nullptr, o, "rd_bcl6") || rd6 != exp_rd) {
            o.failed = true;
            o.log.push_back("CHECK FAIL READ(10) bcl=6 payload mismatch");
        }
    }});

    cases.push_back({"read10_single_multi_and_oor", false, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        m.power_on(true);
        m.insert(iso, false);

        std::vector<uint8_t> d1;
        uint8_t rd1[12] = {0x28, 0, 0, 0, 0, 2, 0, 0, 1, 0};
        send_packet_and_xfer(m, rd1, 0xfff0, &d1, nullptr, o, "rd1");
        log_bytes(o, "rd1_data", d1);

        // Multi-sector split via bcl = 2048
        std::vector<uint8_t> d3;
        uint8_t rd3[12] = {0x28, 0, 0, 0, 0, 5, 0, 0, 3, 0};
        send_packet_and_xfer(m, rd3, 2048, &d3, nullptr, o, "rd3");
        log_bytes(o, "rd3_data", d3);

        // 0-length transfer
        uint8_t rd0[12] = {0x28, 0, 0, 0, 0, 0, 0, 0, 0, 0};
        send_packet_and_xfer(m, rd0, 2048, nullptr, nullptr, o, "rd0");

        // Out-of-range
        uint8_t rdoor[12] = {0x28, 0, 0, 0, 0, 63, 0, 0, 2, 0};
        send_packet_and_xfer(m, rdoor, 2048, nullptr, nullptr, o, "rdoor");
        std::vector<uint8_t> rs;
        uint8_t reqs[12] = {0x03, 0, 0, 0, 18, 0};
        send_packet_and_xfer(m, reqs, 2048, &rs, nullptr, o, "rdoor_rs");
        if (rs.size() >= 14) {
            o.log.push_back(strf("rdoor_rs key=%02x asc=%02x", rs[2] & 0x0f, rs[12]));
        }
    }});

    cases.push_back({"read_toc_formats", false, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        m.power_on(true);
        m.insert(iso, false);
        for (uint8_t fmt = 0; fmt <= 2; ++fmt) {
            for (int msf = 0; msf <= 1; ++msf) {
                std::vector<uint8_t> toc;
                uint8_t cdb[12] = {0x43, uint8_t(msf ? 0x02 : 0x00), fmt, 0, 0, 0, 1, 0, 64, 0};
                send_packet_and_xfer(m, cdb, 2048, &toc, nullptr, o, strf("toc_f%d_m%d", fmt, msf).c_str());
                o.log.push_back(strf("toc_f%d_m%d len=%zu", fmt, msf, toc.size()));
            }
        }
    }});

    cases.push_back({"unknown_packet_command", false, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        m.power_on(true);
        m.insert(iso, false);
        uint8_t bad[12] = {0xff};
        send_packet_and_xfer(m, bad, 2048, nullptr, nullptr, o, "bad");
        std::vector<uint8_t> rs;
        uint8_t reqs[12] = {0x03, 0, 0, 0, 18, 0};
        send_packet_and_xfer(m, reqs, 2048, &rs, nullptr, o, "bad_rs");
        if (rs.size() >= 14) {
            o.log.push_back(strf("bad_rs key=%02x asc=%02x", rs[2] & 0x0f, rs[12]));
        }
    }});

    // RTL-only cases covering features Bochs doesn't implement cleanly
    cases.push_back({"rtl_mode_select_data_out", true, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        auto &rtl = dynamic_cast<Rtl &>(m);
        rtl.power_on(true);
        rtl.insert(iso, false);

        const uint8_t msel[12] = {0x55, 0x10, 0, 0, 0, 0, 0, 0, 24, 0};
        const std::vector<uint8_t> payload = {
            0, 0, 0, 0, 0, 0, 0, 0,
            0x0e, 0x0e, 0x04, 0, 0, 0, 0, 75,
            0x01, 0x55, 0x02, 0xaa, 0, 0, 0, 0
        };
        if (!send_packet_and_xfer(rtl, msel, 2048, nullptr, &payload, o, "msel")) {
            o.failed = true;
            o.log.push_back("CHECK FAIL MODE SELECT(10) did not complete good");
            return;
        }
        if (rtl.service().device().audio_control().volume[0] != 0x55 ||
            rtl.service().device().audio_control().volume[1] != 0xaa) {
            o.failed = true;
            o.log.push_back("CHECK FAIL MODE SELECT(10) volume update lost");
        }
    }});

    cases.push_back({"rtl_mode_select_sub8_bcl", true, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        auto &rtl = dynamic_cast<Rtl &>(m);
        rtl.power_on(true);
        rtl.insert(iso, false);

        const uint8_t msel[12] = {0x55, 0x10, 0, 0, 0, 0, 0, 0, 24, 0};
        const std::vector<uint8_t> p6 = {
            0, 0, 0, 0, 0, 0, 0, 0,
            0x0e, 0x0e, 0x04, 0, 0, 0, 0, 75,
            0x01, 0x61, 0x02, 0xb2, 0, 0, 0, 0
        };
        if (!send_packet_and_xfer(rtl, msel, 6, nullptr, &p6, o, "msel6") ||
            rtl.service().device().audio_control().volume[0] != 0x61 ||
            rtl.service().device().audio_control().volume[1] != 0xb2) {
            o.failed = true;
            o.log.push_back("CHECK FAIL MODE SELECT(10) bcl=6 failed");
            return;
        }
        const std::vector<uint8_t> p4 = {
            0, 0, 0, 0, 0, 0, 0, 0,
            0x0e, 0x0e, 0x04, 0, 0, 0, 0, 75,
            0x01, 0x73, 0x02, 0xc4, 0, 0, 0, 0
        };
        if (!send_packet_and_xfer(rtl, msel, 4, nullptr, &p4, o, "msel4") ||
            rtl.service().device().audio_control().volume[0] != 0x73 ||
            rtl.service().device().audio_control().volume[1] != 0xc4) {
            o.failed = true;
            o.log.push_back("CHECK FAIL MODE SELECT(10) bcl=4 failed");
        }
    }});

    cases.push_back({"rtl_mid_packet_device_reset", true, [](pc386::AtapiReference &m, const std::string &iso, Outcome &o) {
        auto &rtl = dynamic_cast<Rtl &>(m);
        rtl.power_on(true);
        rtl.insert(iso, false);
        // Send READ(10) CDB, then abort before finishing with DEVICE RESET 08h
        rtl.out8(0x176, 0xa0);
        rtl.out8(0x174, 0x00);
        rtl.out8(0x175, 0x08);
        rtl.out8(0x177, 0xa0);
        const uint8_t rd1[12] = {0x28, 0, 0, 0, 0, 1, 0, 0, 1, 0};
        for (int i = 0; i < 6; ++i) rtl.out16(0x170, uint16_t(rd1[i * 2]) | (uint16_t(rd1[i * 2 + 1]) << 8));
        wait_not_busy(rtl);
        // Drain half the DRQ words then issue 08h DEVICE RESET
        for (int i = 0; i < 8; ++i) (void)rtl.in16(0x170);
        rtl.out8(0x177, 0x08);
        wait_not_busy(rtl);
        if (rtl.irq() || rtl.in8(0x174) != 0x14 || rtl.in8(0x175) != 0xeb) {
            o.failed = true;
            o.log.push_back("CHECK FAIL 08h abort left wrong irq or signature");
            return;
        }
        // Clear UA & run a fresh READ(10) to confirm recovery
        const uint8_t tur[12] = {0x00};
        send_packet_and_xfer(rtl, tur, 2048, nullptr, nullptr, o, "post_rst_tur");
        std::vector<uint8_t> d;
        if (!send_packet_and_xfer(rtl, rd1, 2048, &d, nullptr, o, "post_rst_rd") || d.size() != 2048) {
            o.failed = true;
            o.log.push_back("CHECK FAIL post-abort READ(10) failed");
        }
    }});

    return cases;
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::string dir = ".";
    std::string only_case;
    std::set<std::string> divergent;

    for (int i = 1; i < argc; ++i) {
        std::string a = argv[i];
        if (a == "--dir" && i + 1 < argc) dir = argv[++i];
        else if (a == "--case" && i + 1 < argc) only_case = argv[++i];
        else if (a == "--divergent" && i + 1 < argc) {
            std::stringstream ss(argv[++i]);
            std::string item;
            while (std::getline(ss, item, ',')) if (!item.empty()) divergent.insert(item);
        }
    }

    mkdir(dir.c_str(), 0755);
    const std::string iso_path = dir + "/test_64.iso";
    {
        const auto iso = make_iso(64);
        std::ofstream f(iso_path, std::ios::binary);
        f.write(reinterpret_cast<const char *>(iso.data()), std::streamsize(iso.size()));
    }

    auto rtl = std::make_unique<Rtl>();
    auto bochs = pc386::make_atapi_reference();
    const auto cases = make_cases();

    int matched = 0, differed = 0, rtl_only = 0, bad = 0;
    for (const auto &c : cases) {
        if (!only_case.empty() && c.name != only_case) continue;
        Outcome ro;
        c.fn(*rtl, iso_path, ro);
        if (ro.failed) {
            ++bad;
            for (const auto &l : ro.log) if (l.rfind("CHECK ", 0) == 0) std::printf("%s (%s)\n", l.c_str(), c.name.c_str());
        }

        if (c.rtl_only) {
            ++rtl_only;
            std::printf("CASE %s RTL-ONLY%s\n", c.name.c_str(), ro.failed ? " FAIL" : "");
            continue;
        }

        Outcome bo;
        c.fn(*bochs, iso_path, bo);
        if (!bochs->panic().empty()) {
            ++bad;
            std::printf("CHECK Bochs panic in %s: %s\n", c.name.c_str(), bochs->panic().c_str());
            continue;
        }

        const bool equal = (ro.log == bo.log);
        const bool expected_diff = divergent.count(c.name) != 0;
        if (equal) {
            ++matched;
            std::printf("CASE %s MATCH\n", c.name.c_str());
            if (expected_diff) {
                ++bad;
                std::printf("CHECK divergent case %s matched Bochs\n", c.name.c_str());
            }
        } else {
            ++differed;
            std::printf("CASE %s DIFFER%s\n", c.name.c_str(), expected_diff ? "" : " UNEXPECTED");
            const size_t n = std::max(ro.log.size(), bo.log.size());
            for (size_t i = 0; i < n; ++i) {
                const std::string rline = i < ro.log.size() ? ro.log[i] : "<eof>";
                const std::string bline = i < bo.log.size() ? bo.log[i] : "<eof>";
                if (rline != bline) {
                    std::printf("DIFF %s[%zu]: rtl=\"%s\" bochs=\"%s\"\n",
                                c.name.c_str(), i, rline.c_str(), bline.c_str());
                }
            }
            if (!expected_diff) ++bad;
        }
    }

    std::printf("SUMMARY matched=%d differed=%d rtl_only=%d failures=%d\n",
                matched, differed, rtl_only, bad);
    return bad ? 1 : 0;
}
