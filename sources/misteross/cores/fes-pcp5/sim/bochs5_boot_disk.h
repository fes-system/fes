#pragma once

#include "Vpcp5_boot_probe.h"
#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <vector>

// The ATA controller issues one 64-bit disk word at a time. Refuse writes
// and out-of-range accesses instead of changing the supplied boot disk.
class BootDisk {
public:
    explicit BootDisk(const std::vector<uint8_t> &data,const std::vector<uint8_t> &kernel_file) : kernel(kernel_file),image(data) {
        if (image.size()<512 || image.size()%512 || image[510]!=0x55 || image[511]!=0xaa)
            throw std::runtime_error("invalid boot disk or MBR signature");
        const uint8_t *part=image.data()+0x1be;
        if (part[0]!=0x80 || !part[4]) throw std::runtime_error("missing active primary partition");
        for (unsigned i=0;i<4;++i) partition|=uint32_t(part[8+i])<<(8*i);
        sectors=image.size()/512;
        heads=1+part[5]; spt=part[6]&63;
        if (!spt || heads>16 || partition>=sectors) throw std::runtime_error("invalid ATA boot geometry");
        cylinders=sectors/(heads*spt);
    }
    void drive(Vpcp5_boot_probe &dut,unsigned tick) {
        dut.disk_ready=tick%4!=1;
        dut.disk_rvalid=response_tick && tick==response_tick;
        dut.disk_rdata=data;
    }
    void accept(const Vpcp5_boot_probe &dut,unsigned tick) {
        if (!dut.disk_valid || !dut.disk_ready) return;
        if (dut.disk_write) throw std::runtime_error("guest attempted to write the read-only disk fixture");
        const unsigned word=dut.disk_address;
        if (uint64_t(word)*8+8>image.size() || response_tick>tick)
            throw std::runtime_error("invalid or overlapping ATA disk read");
        if ((word&63)!=words%64 || ((word&63) && word/64!=lbas.back()))
            throw std::runtime_error("ATA read skipped a sector word");
        if (!(word&63)) lbas.push_back(word/64);
        data=0;
        for (unsigned i=0;i<8;++i) data|=uint64_t(image[size_t(word)*8+i])<<(i*8);
        response_tick=tick+3; ++words;
    }
    bool check_sector(const uint8_t *guest,unsigned lba) const {
        return words%64==0 && std::find(lbas.begin(),lbas.end(),lba)!=lbas.end() &&
               std::equal(guest,guest+512,image.data()+size_t(lba)*512);
    }
    const std::vector<uint8_t> &kernel;
    unsigned sectors=0,cylinders=0,heads=0,spt=0,partition=0,words=0;
    std::vector<unsigned> lbas;
private:
    const std::vector<uint8_t> &image;
    unsigned response_tick=0;
    uint64_t data=0;
};
