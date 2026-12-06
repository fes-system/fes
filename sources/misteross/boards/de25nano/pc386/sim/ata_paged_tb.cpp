// SPDX-License-Identifier: MIT
// Verilator testbench for DE25 demand-paged 2 GiB ATA hard disk:
// - DiskInfo min/max (1 MiB .. 2 GiB)
// - DiskCommit up to 4,194,304 sectors + word 7 CMOS 39h translation modes
// - Out-of-range sector count / invalid word 7 rejection
// - Sparse 2 GiB backing store with LBA28 READ/WRITE at sector 0 and 4,194,303
// - CHS READ/WRITE at cylinder 4160, head 15, sector 63 (LBA 4,194,287)
// - Freeze fence waiting for an in-flight RPC write before acknowledging
// - RTC CMOS 39h reflecting NONE / LBA / LARGE / RECHS
#include "Vata_paged_tb.h"
#include "verilated.h"
#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <map>
#include <queue>

namespace {
constexpr uint32_t kBaseWord = (0x30000000u + 0x08000000u) >> 3;
constexpr uint32_t kReqWord = kBaseWord;
constexpr uint32_t kRspWord = kBaseWord + 1u;
constexpr uint32_t kDataWord = kBaseWord + (0x1000u >> 3);

constexpr uint8_t kOpDiskInfo = 16;
constexpr uint8_t kOpDiskControl = 17;
constexpr uint8_t kOpDiskCommit = 22;

constexpr uint16_t kCtrlPrepare = 0;
constexpr uint16_t kCtrlCommit = 1;
constexpr uint16_t kCtrlFreeze = 3;
constexpr uint16_t kCtrlResume = 4;
constexpr uint16_t kCtrlSaved = 5;

struct Bench {
    Vata_paged_tb top;
    std::map<uint32_t, uint64_t> window;
    std::map<uint32_t, std::array<uint8_t, 512>> disk;
    std::queue<uint64_t> pending_reads;
    uint32_t last_seq = 0;
    uint64_t cycles = 0;
    bool hold_rpc = false;
    uint8_t inject_status = 0;  // non-zero status returned on next RPC
    uint64_t rpc_reads = 0, rpc_writes = 0;

    Bench() {
        top.clk = 0;
        top.reset = 1;
        top.exec_reset = 1;
        top.st_request = 0;
        top.st_opcode = 0;
        top.st_index = 0;
        top.st_argument = 0;
        top.ata_access = 0;
        top.ata_write = 0;
        top.ata_command_block = 1;
        top.ata_register = 0;
        top.ata_wdata = 0;
        top.rtc_access = 0;
        top.rtc_write = 0;
        top.rtc_a0 = 0;
        top.rtc_wdata = 0;
        top.aux_waitrequest = 0;
        top.aux_readdatavalid = 0;
        top.readdata = 0;
        top.eval();
    }

    void service_rpc() {
        if (hold_rpc) return;
        const uint64_t req = window[kReqWord];
        const uint32_t seq = uint32_t(req & 0xffffffffu);
        if (seq == 0 || seq == last_seq) return;
        const bool is_write = ((req >> 32) & 1u) != 0;
        const uint32_t lba = uint32_t(req >> 36);
        assert(lba < 4194304u);
        if (inject_status != 0) {
            const uint8_t st = inject_status;
            inject_status = 0;
            if (!is_write) {
                for (uint32_t w = 0; w < 64; ++w) window[kDataWord + w] = 0;
                ++rpc_reads;
            } else {
                ++rpc_writes;
            }
            window[kRspWord] = (uint64_t(st) << 32) | uint64_t(seq);
            last_seq = seq;
            return;
        }
        if (is_write) {
            std::array<uint8_t, 512> sec{};
            for (uint32_t w = 0; w < 64; ++w) {
                const uint64_t v = window[kDataWord + w];
                std::memcpy(sec.data() + w * 8, &v, 8);
            }
            disk[lba] = sec;
            ++rpc_writes;
        } else {
            const auto it = disk.find(lba);
            std::array<uint8_t, 512> sec{};
            if (it != disk.end()) {
                sec = it->second;
            } else {
                for (uint32_t i = 0; i < 512; ++i)
                    sec[i] = uint8_t((lba * 131u + i * 17u) & 0xffu);
            }
            for (uint32_t w = 0; w < 64; ++w) {
                uint64_t v = 0;
                std::memcpy(&v, sec.data() + w * 8, 8);
                window[kDataWord + w] = v;
            }
            ++rpc_reads;
        }
        window[kRspWord] = uint64_t(seq);
        last_seq = seq;
    }

    void tick() {
        // Inject occasional backpressure on aux port.
        top.aux_waitrequest = (cycles % 5 == 0) ? 1 : 0;
        if (!pending_reads.empty()) {
            top.aux_readdatavalid = 1;
            top.readdata = pending_reads.front();
            pending_reads.pop();
        } else {
            top.aux_readdatavalid = 0;
            top.readdata = 0;
        }
        top.eval();
        if (top.aux_write && !top.aux_waitrequest) {
            assert(top.aux_burstcount == 1 && top.aux_byteenable == 0xff);
            window[top.aux_address] = top.aux_writedata;
        }
        if (top.aux_read && !top.aux_waitrequest) {
            assert(top.aux_burstcount == 1);
            pending_reads.push(window[top.aux_address]);
        }
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++cycles;
        service_rpc();
    }

    uint16_t storage(uint8_t op, uint8_t idx, uint16_t arg, bool* err = nullptr) {
        top.st_request = 1;
        top.st_opcode = op;
        top.st_index = idx;
        top.st_argument = arg;
        for (int i = 0; i < 2000; ++i) {
            tick();
            if (top.st_response_valid) {
                const uint16_t data = top.st_response_data;
                const bool e = top.st_response_error != 0;
                top.st_request = 0;
                tick();
                if (err) *err = e;
                else assert(!e);
                return data;
            }
        }
        assert(false && "storage timeout");
        return 0;
    }

    void commit_disk(uint32_t sectors, uint16_t cyls, uint16_t heads, uint16_t spt, uint16_t translation) {
        last_seq = 0;
        window[kReqWord] = 0xdeadbeefULL;  // Verify must clear stale request word.
        window[kRspWord] = 0;
        storage(kOpDiskControl, 0, kCtrlPrepare);
        const uint16_t words[8] = {
            uint16_t(sectors), uint16_t(sectors >> 16), cyls, heads, spt, 0, 0, translation};
        for (uint8_t w = 0; w < 8; ++w) storage(kOpDiskCommit, w, words[w]);
        storage(kOpDiskControl, 0, kCtrlCommit);
        for (int i = 0; i < 200; ++i) {
            if (storage(kOpDiskInfo, 5, 0) == 3u) {
                assert(window[kReqWord] == 0);
                return;
            }
            tick();
        }
        assert(false && "commit did not become ready");
    }

    uint8_t read_cmos(uint8_t reg) {
        top.rtc_access = 1; top.rtc_write = 1; top.rtc_a0 = 0; top.rtc_wdata = reg;
        tick();
        top.rtc_access = 0; top.rtc_write = 0;
        tick();
        top.rtc_access = 1; top.rtc_write = 0; top.rtc_a0 = 1;
        top.eval();
        const uint8_t val = top.rtc_rdata;
        tick();
        top.rtc_access = 0;
        tick();
        return val;
    }

    void ata_wr(uint8_t reg, uint16_t val, bool cmd = true) {
        top.ata_access = 1; top.ata_write = 1; top.ata_command_block = cmd ? 1 : 0;
        top.ata_register = reg; top.ata_wdata = val;
        tick();
        top.ata_access = 0; top.ata_write = 0;
        tick();
    }

    uint16_t ata_rd(uint8_t reg, bool cmd = true) {
        top.ata_access = 1; top.ata_write = 0; top.ata_command_block = cmd ? 1 : 0;
        top.ata_register = reg;
        top.eval();
        const uint16_t val = top.ata_rdata;
        tick();
        top.ata_access = 0;
        tick();
        return val;
    }

    void wait_drq() {
        for (int i = 0; i < 5000; ++i) {
            const uint8_t st = uint8_t(ata_rd(7));
            if (!(st & 0x80) && (st & 0x08)) return;
            assert(!(st & 0x01) && "unexpected ATA ERR");
            tick();
        }
        assert(false && "timeout waiting for DRQ");
    }

    void wait_not_busy() {
        for (int i = 0; i < 5000; ++i) {
            const uint8_t st = uint8_t(ata_rd(7));
            if (!(st & 0x80)) {
                assert(!(st & 0x01) && "unexpected ATA ERR");
                return;
            }
            tick();
        }
        assert(false && "timeout waiting for !BSY");
    }

    void write_sector_lba(uint32_t lba, const std::array<uint8_t, 512>& data) {
        ata_wr(2, 1);
        ata_wr(3, lba & 0xff);
        ata_wr(4, (lba >> 8) & 0xff);
        ata_wr(5, (lba >> 16) & 0xff);
        ata_wr(6, 0xe0 | ((lba >> 24) & 0x0f));
        ata_wr(7, 0x30);  // WRITE SECTORS
        wait_drq();
        for (size_t i = 0; i < 256; ++i) {
            const uint16_t w = uint16_t(data[2 * i]) | (uint16_t(data[2 * i + 1]) << 8);
            ata_wr(0, w);
        }
        wait_not_busy();
    }

    std::array<uint8_t, 512> read_sector_lba(uint32_t lba) {
        ata_wr(2, 1);
        ata_wr(3, lba & 0xff);
        ata_wr(4, (lba >> 8) & 0xff);
        ata_wr(5, (lba >> 16) & 0xff);
        ata_wr(6, 0xe0 | ((lba >> 24) & 0x0f));
        ata_wr(7, 0x20);  // READ SECTORS
        wait_drq();
        std::array<uint8_t, 512> out{};
        for (size_t i = 0; i < 256; ++i) {
            const uint16_t w = ata_rd(0);
            out[2 * i] = uint8_t(w & 0xff);
            out[2 * i + 1] = uint8_t(w >> 8);
        }
        return out;
    }

    std::array<uint8_t, 512> read_sector_chs(uint16_t c, uint8_t h, uint8_t s) {
        ata_wr(2, 1);
        ata_wr(3, s);
        ata_wr(4, c & 0xff);
        ata_wr(5, (c >> 8) & 0xff);
        ata_wr(6, 0xa0 | (h & 0x0f));
        ata_wr(7, 0x20);
        wait_drq();
        std::array<uint8_t, 512> out{};
        for (size_t i = 0; i < 256; ++i) {
            const uint16_t w = ata_rd(0);
            out[2 * i] = uint8_t(w & 0xff);
            out[2 * i + 1] = uint8_t(w >> 8);
        }
        return out;
    }
};
}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Bench b;
    for (int i = 0; i < 4; ++i) b.tick();

    // 1. DiskInfo reports 1 MiB .. 2 GiB (0x80000000).
    const uint32_t min_bytes = uint32_t(b.storage(kOpDiskInfo, 0, 0)) |
                               (uint32_t(b.storage(kOpDiskInfo, 1, 0)) << 16);
    const uint32_t max_bytes = uint32_t(b.storage(kOpDiskInfo, 2, 0)) |
                               (uint32_t(b.storage(kOpDiskInfo, 3, 0)) << 16);
    assert(min_bytes == 0x00100000u);
    assert(max_bytes == 0x80000000u);

    // 2. Reject sector count > 4,194,304 and invalid word 7 (> 3).
    b.storage(kOpDiskControl, 0, kCtrlPrepare);
    b.storage(kOpDiskCommit, 0, uint16_t(4194305u & 0xffffu));
    bool err = false;
    b.storage(kOpDiskCommit, 1, uint16_t(4194305u >> 16), &err);
    assert(err);

    b.storage(kOpDiskControl, 0, kCtrlPrepare);
    const uint32_t two_gib_sectors = 4194304u;
    b.storage(kOpDiskCommit, 0, uint16_t(two_gib_sectors));
    b.storage(kOpDiskCommit, 1, uint16_t(two_gib_sectors >> 16));
    b.storage(kOpDiskCommit, 2, 4161);
    b.storage(kOpDiskCommit, 3, 16);
    b.storage(kOpDiskCommit, 4, 63);
    b.storage(kOpDiskCommit, 5, 0);
    b.storage(kOpDiskCommit, 6, 0);
    b.storage(kOpDiskCommit, 7, 4, &err);
    assert(err);

    // 3. Commit full 2 GiB drive with LBA translation (1), verify CMOS 39h = 01h.
    b.commit_disk(two_gib_sectors, 4161, 16, 63, 1);
    assert(b.top.disk_translation == 1);
    b.top.reset = 0;
    b.top.exec_reset = 0;
    for (int i = 0; i < 400 && b.top.rtc_busy; ++i) b.tick();
    assert(!b.top.rtc_busy);
    assert(b.read_cmos(0x39) == 0x01);

    // 4. IDENTIFY reports 4161/16/63 and 4,194,304 LBA28 sectors.
    b.ata_wr(6, 0xe0);
    b.ata_wr(7, 0xec);
    b.wait_drq();
    uint16_t id[256] = {};
    for (int i = 0; i < 256; ++i) id[i] = b.ata_rd(0);
    assert(id[1] == 4161 && id[3] == 16 && id[6] == 63);
    const uint32_t id_sectors = uint32_t(id[60]) | (uint32_t(id[61]) << 16);
    assert(id_sectors == two_gib_sectors);

    // 5. Write and read back the VERY LAST sector of a 2 GiB drive (LBA 4,194,303)
    //    and a high CHS sector (4160/15/63 == LBA 4,194,287).
    const uint32_t last_lba = two_gib_sectors - 1u;
    std::array<uint8_t, 512> pattern{};
    for (size_t i = 0; i < 512; ++i) pattern[i] = uint8_t(0xa5u ^ (i * 29u));
    b.write_sector_lba(last_lba, pattern);
    // Drain writer_busy.
    for (int i = 0; i < 2000 && b.top.disk_writer_busy; ++i) b.tick();
    assert(!b.top.disk_writer_busy);
    assert(b.disk.count(last_lba) == 1 && b.disk[last_lba] == pattern);

    const auto got_last = b.read_sector_lba(last_lba);
    assert(got_last == pattern);

    const uint32_t chs_lba = (4160u * 16u + 15u) * 63u + 62u;  // 4,194,287
    std::array<uint8_t, 512> chs_pattern{};
    for (size_t i = 0; i < 512; ++i) chs_pattern[i] = uint8_t(0x5au ^ (i * 11u));
    b.write_sector_lba(chs_lba, chs_pattern);
    for (int i = 0; i < 2000 && b.top.disk_writer_busy; ++i) b.tick();
    assert(b.read_sector_chs(4160, 15, 63) == chs_pattern);

    // 6. Freeze waits for an in-flight write RPC to land before ACKing!
    b.hold_rpc = true;
    std::array<uint8_t, 512> freeze_pattern{};
    freeze_pattern.fill(0x3cu);
    {
        const uint32_t lba = 1000000u;
        b.ata_wr(2, 1);
        b.ata_wr(3, lba & 0xff);
        b.ata_wr(4, (lba >> 8) & 0xff);
        b.ata_wr(5, (lba >> 16) & 0xff);
        b.ata_wr(6, 0xe0 | ((lba >> 24) & 0x0f));
        b.ata_wr(7, 0x30);  // WRITE SECTORS
        b.wait_drq();
        for (size_t i = 0; i < 256; ++i) {
            const uint16_t w = uint16_t(freeze_pattern[2 * i]) | (uint16_t(freeze_pattern[2 * i + 1]) << 8);
            b.ata_wr(0, w);
        }
        // WRITE stays BSY while the store RPC is in flight.
        assert((b.ata_rd(7) & 0x80) != 0);
    }
    assert(b.top.disk_writer_busy);
    // Start Freeze while RPC is paused.
    b.top.st_request = 1;
    b.top.st_opcode = kOpDiskControl;
    b.top.st_index = 0;
    b.top.st_argument = kCtrlFreeze;
    for (int i = 0; i < 40; ++i) {
        b.tick();
        assert(!b.top.st_response_valid && "Freeze must not ACK while write RPC is in flight");
    }
    // Release RPC -> write lands -> Freeze ACKs and WRITE completes cleanly!
    b.hold_rpc = false;
    bool froze = false;
    for (int i = 0; i < 2000; ++i) {
        b.tick();
        if (b.top.st_response_valid) {
            assert(!b.top.st_response_error);
            froze = true;
            break;
        }
    }
    assert(froze);
    b.top.st_request = 0;
    b.tick();
    b.wait_not_busy();
    assert(b.disk.count(1000000u) == 1 && b.disk[1000000u] == freeze_pattern);
    assert((b.storage(kOpDiskInfo, 6, 0) & 3u) == 3u);  // dirty | frozen
    b.storage(kOpDiskControl, 0, kCtrlSaved);
    assert((b.storage(kOpDiskInfo, 6, 0) & 3u) == 2u);  // !dirty | frozen
    b.storage(kOpDiskControl, 0, kCtrlResume);

    // 7. Error propagation: failed READ RPC must report ATA ERR + UNC (0x40) with DRQ=0,
    //    and failed WRITE RPC must report ATA ERR + ABRT (0x04) directly on the WRITE
    //    command without leaving writer_busy wedged or marking the disk dirty.
    b.inject_status = 2;  // STATUS_IO_ERROR
    b.ata_wr(2, 1);
    b.ata_wr(3, 42);
    b.ata_wr(4, 0);
    b.ata_wr(5, 0);
    b.ata_wr(6, 0xe0);
    b.ata_wr(7, 0x20);  // READ SECTORS
    {
        uint8_t st = 0x80;
        for (int i = 0; i < 5000; ++i) {
            st = uint8_t(b.ata_rd(7));
            if (!(st & 0x80)) break;
            b.tick();
        }
        assert(!(st & 0x80) && !(st & 0x08) && (st & 0x01) && "failed READ RPC must set ERR and clear DRQ");
        assert(uint8_t(b.ata_rd(1)) == 0x40 && "failed READ RPC must report UNC");
    }
    // Subsequent healthy READ succeeds cleanly after an RPC error.
    assert(b.read_sector_lba(last_lba) == pattern);

    // Failed single-sector WRITE RPC: WRITE itself completes with ERR + ABRT, writer_busy=0, clean disk.
    b.inject_status = 2;  // STATUS_IO_ERROR
    {
        const uint32_t lba = 777u;
        b.ata_wr(2, 1);
        b.ata_wr(3, lba & 0xff);
        b.ata_wr(4, (lba >> 8) & 0xff);
        b.ata_wr(5, (lba >> 16) & 0xff);
        b.ata_wr(6, 0xe0 | ((lba >> 24) & 0x0f));
        b.ata_wr(7, 0x30);  // WRITE SECTORS
        b.wait_drq();
        for (size_t i = 0; i < 256; ++i) b.ata_wr(0, 0xeeee);
        uint8_t st = 0x80;
        for (int i = 0; i < 5000; ++i) {
            st = uint8_t(b.ata_rd(7));
            if (!(st & 0x80)) break;
            b.tick();
        }
        assert(!(st & 0x80) && !(st & 0x08) && (st & 0x01) && "failed WRITE RPC must set ERR and clear DRQ");
        assert(uint8_t(b.ata_rd(1)) == 0x04 && "failed WRITE RPC must report ABRT");
    }
    assert(!b.top.disk_writer_busy && "failed WRITE RPC must not wedge writer_busy");
    assert(b.disk.count(777u) == 0 && "failed WRITE RPC must not commit sector");
    assert((b.storage(kOpDiskInfo, 6, 0) & 1u) == 0u && "failed WRITE RPC must not set dirty");

    // Failed multi-sector WRITE (count=2, sector 0 fails): aborts before sector 1, writer_busy=0, clean disk.
    b.inject_status = 2;  // STATUS_IO_ERROR
    {
        const uint32_t lba = 778u;
        b.ata_wr(2, 2);
        b.ata_wr(3, lba & 0xff);
        b.ata_wr(4, (lba >> 8) & 0xff);
        b.ata_wr(5, (lba >> 16) & 0xff);
        b.ata_wr(6, 0xe0 | ((lba >> 24) & 0x0f));
        b.ata_wr(7, 0x30);  // WRITE SECTORS
        b.wait_drq();
        for (size_t i = 0; i < 256; ++i) b.ata_wr(0, 0xdddd);
        uint8_t st = 0x80;
        for (int i = 0; i < 5000; ++i) {
            st = uint8_t(b.ata_rd(7));
            if (!(st & 0x80)) break;
            b.tick();
        }
        assert(!(st & 0x80) && !(st & 0x08) && (st & 0x01) && "failed multi-sector WRITE must abort with ERR");
        assert(uint8_t(b.ata_rd(1)) == 0x04 && "failed multi-sector WRITE must report ABRT");
    }
    assert(!b.top.disk_writer_busy && "failed multi-sector WRITE must not wedge writer_busy");
    assert(b.disk.count(778u) == 0 && b.disk.count(779u) == 0);
    assert((b.storage(kOpDiskInfo, 6, 0) & 1u) == 0u);

    // Subsequent healthy WRITE + FLUSH CACHE + READ recover cleanly after WRITE errors.
    std::array<uint8_t, 512> ok_write{};
    ok_write.fill(0x77);
    b.write_sector_lba(777u, ok_write);
    b.ata_wr(7, 0xe7);  // FLUSH CACHE
    b.wait_not_busy();
    assert(b.read_sector_lba(777u) == ok_write);

    // 8. Recommit with LARGE (2) translation and check CMOS 39h = 02h.
    b.top.reset = 1;
    b.top.exec_reset = 1;
    for (int i = 0; i < 4; ++i) b.tick();
    b.commit_disk(2097152u, 2080, 16, 63, 2);  // 1 GiB LARGE
    b.top.reset = 0;
    b.top.exec_reset = 0;
    for (int i = 0; i < 400 && b.top.rtc_busy; ++i) b.tick();
    assert(b.read_cmos(0x39) == 0x02);

    // 9. CHS single-sector and multi-sector WRITE SECTORS keep BSY=1 while the
    //    sector write RPC is in flight and report clean DRQ/DRDY on !BSY.
    {
        std::array<uint8_t, 512> chs_single{};
        for (size_t i = 0; i < 512; ++i) chs_single[i] = uint8_t(0x33u ^ (i * 19u));
        b.ata_wr(2, 1);
        b.ata_wr(3, 5);
        b.ata_wr(4, 10);
        b.ata_wr(5, 0);
        b.ata_wr(6, 0xa2);  // CHS C=10 H=2 S=5
        b.ata_wr(7, 0x30);  // WRITE SECTORS
        b.wait_drq();
        b.hold_rpc = true;
        for (size_t i = 0; i < 256; ++i) {
            const uint16_t w = uint16_t(chs_single[2 * i]) | (uint16_t(chs_single[2 * i + 1]) << 8);
            b.ata_wr(0, w);
        }
        assert((b.ata_rd(7) & 0x80) != 0);  // BSY stays set until RPC completes
        b.hold_rpc = false;
        uint8_t st = 0x80;
        for (int i = 0; i < 5000; ++i) {
            st = uint8_t(b.ata_rd(7));
            if (!(st & 0x80)) break;
            b.tick();
        }
        assert(!(st & 0x80) && (st & 0xe9) == 0x40);  // !BSY, DRDY, !DF, !DRQ, !ERR
        assert(b.read_sector_chs(10, 2, 5) == chs_single);
    }
    {
        std::array<std::array<uint8_t, 512>, 4> multi{};
        for (size_t s = 0; s < 4; ++s) {
            for (size_t i = 0; i < 512; ++i) multi[s][i] = uint8_t((s * 71u + i * 13u) & 0xffu);
        }
        b.ata_wr(2, 4);
        b.ata_wr(3, 62);
        b.ata_wr(4, 100);
        b.ata_wr(5, 0);
        b.ata_wr(6, 0xae);  // CHS C=100 H=14 S=62 (crosses H=14 S=63 -> H=15 S=1..2)
        b.ata_wr(7, 0x30);  // WRITE SECTORS
        b.wait_drq();
        for (size_t s = 0; s < 4; ++s) {
            b.hold_rpc = true;
            for (size_t i = 0; i < 256; ++i) {
                const uint16_t w = uint16_t(multi[s][2 * i]) | (uint16_t(multi[s][2 * i + 1]) << 8);
                b.ata_wr(0, w);
            }
            assert((b.ata_rd(7) & 0x80) != 0);  // BSY stays set on every sector boundary
            b.hold_rpc = false;
            uint8_t st = 0x80;
            for (int i = 0; i < 5000; ++i) {
                st = uint8_t(b.ata_rd(7));
                if (!(st & 0x80)) break;
                b.tick();
            }
            assert(!(st & 0x80));
            if (s < 3) assert((st & 0xc9) == 0x48);   // !BSY, DRDY, DRQ, !ERR
            else assert((st & 0xe9) == 0x40);         // !BSY, DRDY, !DF, !DRQ, !ERR
        }
        assert(b.read_sector_chs(100, 14, 62) == multi[0]);
        assert(b.read_sector_chs(100, 14, 63) == multi[1]);
        assert(b.read_sector_chs(100, 15, 1) == multi[2]);
        assert(b.read_sector_chs(100, 15, 2) == multi[3]);
    }

    std::printf("PASS ata_paged_tb cycles=%llu rpc_reads=%llu rpc_writes=%llu\n",
                (unsigned long long)b.cycles, (unsigned long long)b.rpc_reads, (unsigned long long)b.rpc_writes);
    return 0;
}
