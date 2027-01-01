// SPDX-License-Identifier: GPL-3.0-or-later
// Check clipped half-plane intersections using host integer division.
#include "Vfes_sst1_spans.h"
#include <algorithm>
#include <array>
#include <cstdint>
#include <iostream>
#include <random>
#include <stdexcept>

static void check(bool valid) {
    if (!valid) throw std::runtime_error("span bounds or handshake");
}

int main() {
    Vfes_sst1_spans d;
    auto tick = [&]() {
        d.clk = 0; d.eval();
        d.clk = 1; d.eval();
    };
    d.reset=1; d.start=0; d.take=0;
    tick();
    d.reset=0;
    std::mt19937 gen(3451);
    unsigned rows=0, empty=0, stalled=0;
    for (unsigned i=0; i<16384; ++i) {
        d.negative=i&1;
        d.x0=gen()%300; d.x1=d.x0+1+gen()%(640-d.x0);
        d.y0=gen()%464; d.y1=d.y0+1+gen()%16;
        if (i%113==0) { d.y0=0; d.y1=480; }
        std::array<int,3> x{}, y{};
        d.vx=d.vy=0;
        for (int k=0;k<3;++k) {
            // Include horizontal edges, exact ties and the full signed
            // 12.4 range. Exercise both signs and large clipped limits.
            x[k]=int(gen()%65536)-32768; y[k]=int(gen()%65536)-32768;
            if (i%8==0 || i%8==1) {
                x[k]=int(gen()%640)*16+8;
                y[k]=(int(d.y0)+int(gen()%16))*16+8;
            }
            if (i%8==2 && k==1) y[k]=y[0];
            if (i%8==3 && k==1) x[k]=x[0];
            if (i%8==4 && k<2) x[k]=y[k]=k?32767:-32768;
            if (i%8==5) y[k]=int(d.y0)*16+8;
            d.vx|=uint64_t(uint16_t(x[k]))<<(k*16);
            d.vy|=uint64_t(uint16_t(y[k]))<<(k*16);
        }
        d.start=1; tick(); d.start=0;
        check(!d.valid);
        if (i%47==0) {
            for (unsigned j=0;j<i%12;++j) tick();
            d.reset=1; tick(); d.reset=0;
            for (int n=0;n<9;++n) { tick(); check(!d.valid); }
            continue;
        }
        for (int row=d.y0;row<d.y1;++row) {
            int left=d.x0,right=d.x1;
            for (int k=0;k<3;++k) {
                int j=(k+1)%3, sign=d.negative?1:-1;
                int dx=(y[j]-y[k])*sign,dy=(x[k]-x[j])*sign;
                int64_t value=int64_t(8-x[k])*dx+int64_t(row*16+8-y[k])*dy;
                if (!dx) {
                    if (value<0 || (!value && dy<=0)) right=0;
                } else {
                    int64_t n=dx>0?-value:value;
                    int den=16*std::abs(dx);
                    int bound=n<=0?0:int(std::min<int64_t>(1023,1+(n-1)/den));
                    if (dx>0) left=std::max(left,bound);
                    else right=std::min(right,bound);
                }
            }
            // Six clocks to the first result. Each successful transfer
            // exposes the next row immediately, even after a stall.
            if (row==d.y0) for (int k=0;k<6;++k) {check(!d.valid);tick();}
            unsigned hold=gen()%4;
            if (i%113==0 && (i&1)) hold=0;
            for (unsigned k=0;k<=hold;++k) {
                check(d.valid && d.row==row && d.left==left && d.right==right);
                d.take=k==hold; tick(); d.take=0;
            }
            ++rows; empty+=left>=right; stalled+=hold;
        }
        check(!d.valid);
    }
    check(rows>195000 && empty>50000 && rows-empty>10000 && stalled>150000);
    std::cout << "PASS span edges " << rows << " rows, " << empty << " empty and "
              << stalled << " stalled cycles\n";
}
