// SPDX-License-Identifier: MIT
#include "Vmedium_top.h"
#include "verilated.h"
#include "rotating_disk.h"
#include <cstdio>
#include <cstdlib>
#include <memory>
#include <fstream>
#include <vector>
#include <stdexcept>
int main(int argc,char**argv){
 Verilated::commandArgs(argc,argv);
 if(argc<4)return 2;
 Vmedium_top t;RotatingDisk expected(argv[1]);
 uint64_t ticks=0,compared=0,fluxes=0;unsigned worst_build=0,reference_phase=0;
 t.clk=0;t.reset=1;t.ref_ce=0;t.disk_ready=0;t.drive_pins=4;t.drive_ddr=7;
 t.write_addr=0;t.write_data=0;t.write_enable=0;
 auto tick=[&](bool check=true){
  reference_phase+=16000000;t.ref_ce=reference_phase>=52224000;
  if(t.ref_ce)reference_phase-=52224000;t.clk=0;t.eval();
  if(!t.reset && check){
   if(t.halftrack!=expected.halftrack || t.rotation!=expected.rotation){
    std::fprintf(stderr,"position mismatch at %llu head %u/%u angle %u/%u\n",(unsigned long long)ticks,t.halftrack,expected.halftrack,t.rotation,expected.rotation);std::exit(1);
   }
   if((t.halftrack&1) && (t.cache_ready||t.flux))throw std::runtime_error("half-track exposed cached track or flux");
   if(t.write_block!=1023){
    unsigned track=t.halftrack/2, start=0;
    for(unsigned n=1;n<track;++n)start+=n<=17?21:n<=24?19:n<=30?18:17;
    unsigned zone=track<=17?3:track<=24?2:track<=30?1:0;
    unsigned stride=zone==3?362:zone==2?371:zone==1?366:363;
    unsigned pos=t.debug_byte_addr%stride;
    if(!t.cache_ready || zone!=t.track_zone || pos<15 || pos>=29 ||
       t.write_block!=start+t.debug_byte_addr/stride)
     throw std::runtime_error("invalid writable field or block");
   }
   bool want=t.cache_ready&&expected.flux(t.ref_ce,t.drive_pins&4);
   if(bool(t.flux)!=want){
    std::fprintf(stderr,"flux mismatch at %llu head%u angle%u cache%u byte%u=%02x got%u want%u\n",(unsigned long long)ticks,t.halftrack,t.rotation,t.cache_ready,t.debug_byte_addr,t.debug_byte,t.flux,want);std::exit(1);
   }
   if(t.cache_ready&&t.ref_ce&&(t.drive_pins&4)){++compared;fluxes+=t.flux;}
   if(!t.disk_ready && (t.cache_ready||t.flux))throw std::runtime_error("removed disk still visible");
  }
  t.clk=1;t.eval();++ticks;
  if(!t.reset){expected.move(t.drive_pins,t.drive_ddr);expected.advance(t.ref_ce,t.drive_pins&4);}
 };
 for(int i=0;i<4;++i)tick(false);t.reset=0;t.disk_ready=1;
 auto build=[&](){unsigned start=ticks;while(!t.cache_ready){tick();if(ticks-start>50000)throw std::runtime_error("track build timeout");}worst_build=std::max(worst_build,unsigned(ticks-start));};
 auto step=[&](int dir){t.drive_pins=(t.drive_pins&~3)|((expected.halftrack+dir)&3);for(int i=0;i<9;++i)tick();};
 auto seek=[&](unsigned track){while(expected.halftrack!=track*2)step(expected.halftrack<track*2?1:-1);build();};
 auto revolution=[&](){auto start=compared;while(compared-start<3200000)tick();};
 build();
 // A half-step must blank an already valid track without disturbing the
 // spindle. Returning to the same track reuses that cache at the new angle;
 // crossing onto the next full track waits for its own cache rebuild.
 step(1);if(expected.halftrack!=37 || t.cache_ready || t.flux)throw std::runtime_error("half-track not blank");
 auto angle_before=expected.rotation;for(unsigned i=0;i<100000;++i)tick();
 if(expected.rotation==angle_before)throw std::runtime_error("half-track stopped spindle");
 step(-1);if(expected.halftrack!=36 || !t.cache_ready)throw std::runtime_error("same-track cache not restored");
 auto pulses_before=fluxes;for(unsigned i=0;i<100000;++i)tick();
 if(fluxes==pulses_before)throw std::runtime_error("full-track flux did not resume");
 step(1);step(1);if(expected.halftrack!=38)throw std::runtime_error("next full-track seek failed");
 build();
 // Enter the same half-track from the higher integer track and return there;
 // its cached track must survive the blank position without rebuilding.
 step(-1);if(expected.halftrack!=37 || t.cache_ready || t.flux)throw std::runtime_error("higher-side half-track not blank");
 step(1);if(expected.halftrack!=38 || !t.cache_ready)throw std::runtime_error("higher-side cache not restored");
 step(-1);step(-1);build();
 for(unsigned track=1;track<=35;++track){
  seek(track);revolution();
  std::printf("track%02u zone%u complete revolution passed at angle%u\n",track,RotatingDisk::zone(track),t.rotation);
 }
 // Motor stop and input-direction gating do not move the head/spindle.
 t.drive_pins&=~4;auto angle=expected.rotation;for(unsigned i=0;i<10000;++i)tick();
 if(expected.rotation!=angle)throw std::runtime_error("motor stop lost angle");
 t.drive_pins|=4;t.drive_ddr=0;t.drive_pins=(t.drive_pins&~3)|((expected.halftrack-1)&3);
 for(unsigned i=0;i<50;++i)tick();if(expected.halftrack!=70)throw std::runtime_error("input step moved head");
 t.drive_pins=(t.drive_pins&~3)|(expected.halftrack&3);t.drive_ddr=7;
 // Halftrack, rail and zone changes preserve angular phase.
 step(1);if(expected.halftrack!=70)throw std::runtime_error("upper head limit failed");
 seek(1);step(-1);if(expected.halftrack!=2)throw std::runtime_error("lower head limit failed");
 t.drive_pins=(t.drive_pins&~3)|(expected.halftrack&3);
 // Remove and replace all bytes while the motor continues running and the
 // head is parked between tracks. A finished rebuild is still invisible
 // until the head returns to a full track.
 step(1);if(expected.halftrack!=3)throw std::runtime_error("odd-track replacement seek failed");
 t.disk_ready=0;for(unsigned i=0;i<100;++i)tick();
 std::ifstream in(argv[3],std::ios::binary);std::vector<unsigned char>replacement((std::istreambuf_iterator<char>(in)),{});
 if(replacement.size()!=174848)return 2;
 for(unsigned i=0;i<replacement.size();i+=2){t.write_addr=i;t.write_data=replacement[i]|(replacement[i+1]<<8);t.write_enable=3;tick();}
 t.write_enable=0;tick();
 RotatingDisk replacement_disk(argv[2]);expected.tracks=std::move(replacement_disk.tracks);
 t.disk_ready=1;for(unsigned i=0;i<50000;++i)tick();
 if(t.cache_ready || t.flux)throw std::runtime_error("replacement visible on half-track");
 step(-1);build();
 for(auto track:{1u,18u,25u,31u}){seek(track);t.drive_pins^=0x60;revolution();}
 std::printf("PASS: %llu reference ticks, %llu flux pulses, max build%u system clocks (%.3fms at52.224MHz), all35 tracks plus four replacement tracks\n",(unsigned long long)compared,(unsigned long long)fluxes,worst_build,worst_build/52224.0);
}
