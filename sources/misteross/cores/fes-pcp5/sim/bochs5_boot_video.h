#pragma once

#include "Vpcp5_boot_probe.h"
#include "pc386_ddr_model.h"
#include "vga_reference.h"
#include <vector>

struct VideoByte {
    uint32_t address;
    uint8_t data;
    bool write;
    bool operator==(const VideoByte &b) const { return address==b.address && data==b.data && write==b.write; }
};

// Observe the CPU aperture separately from the backing store: a single VGA
// write may change several planes, or none, according to its registers.
class BootVideo {
public:
    pc386::Window window;
    pc386::Port ddr{window,0x5eed0001,"VGA port 1"};
    std::vector<VideoByte> cpu_bytes;
    unsigned writes=0, reads=0;

    void drive(Vpcp5_boot_probe &dut,unsigned tick) {
        pc386::PortSignals signals{&dut.p1_address,&dut.p1_burstcount,&dut.p1_read,&dut.p1_write,&dut.p1_writedata,
                                   &dut.p1_byteenable,&dut.p1_waitrequest,&dut.p1_readdata,&dut.p1_readdatavalid};
        ddr.drive(signals,tick);
    }

    void observe(const Vpcp5_boot_probe &dut) {
        if (dut.mmio_valid && dut.mmio_ready) {
            if (pending) throw std::runtime_error("overlapping VGA memory requests");
            const uint32_t addr=uint32_t(dut.mmio_addr)<<2;
            if (dut.mmio_write) {
                append(addr,dut.mmio_be,dut.mmio_wdata,true);
            } else {
                address=addr;
                pending=dut.mmio_be;
            }
        }
        if (dut.mmio_rvalid) {
            if (!pending) throw std::runtime_error("unsolicited VGA read response");
            append(address,pending,dut.mmio_rdata,false);
            pending=0;
        }
    }

    void check_planes(const pc386::VgaReference &reference) {
        const auto *expected=reference.vram();
        for (unsigned n=0;n<256*1024;++n) {
            if (window.byte(pc386::VRAM_OFFSET+n)!=expected[n]) {
                std::fprintf(stderr,"VGA planar mismatch at %x: RTL %02x Bochs %02x\n",n,window.byte(pc386::VRAM_OFFSET+n),expected[n]);
                throw std::runtime_error("final VGA plane bytes differ");
            }
        }
    }

private:
    unsigned pending=0;
    uint32_t address=0;
    void append(uint32_t addr,unsigned enables,uint32_t value,bool write) {
        for (unsigned lane=0;lane<4;++lane) if (enables&(1u<<lane)) {
            cpu_bytes.push_back({addr+lane,uint8_t(value>>(8*lane)),write});
            if (write) ++writes; else ++reads;
        }
    }
};
