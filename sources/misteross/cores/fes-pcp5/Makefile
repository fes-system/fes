# Private DE25 execution-engine simulation. QUAKE_EXE selects the existing DOS fixture.
VERILATOR ?= verilator
JOBS ?= 4
OUT := $(abspath ../../build/sim/fes-pcp5)
CLOCK_PROFILE ?= bringup
# Every faster profile uses the high-clock RTL (boards/de25nano/pcp5/clocks.py).
ifeq ($(CLOCK_PROFILE),c46)
PCP5_MACHINE_HZ := 68115942
else ifeq ($(CLOCK_PROFILE),c47)
PCP5_MACHINE_HZ := 66666667
else ifeq ($(CLOCK_PROFILE),c48)
PCP5_MACHINE_HZ := 65277778
else ifeq ($(CLOCK_PROFILE),target100)
PCP5_MACHINE_HZ := 101075269
else ifneq ($(CLOCK_PROFILE),bringup)
$(error Unknown P5 focused simulation clock profile $(CLOCK_PROFILE))
endif
ifneq ($(CLOCK_PROFILE),bringup)
# Keep binaries separate even when OUT is overridden for a local experiment.
override OUT := $(OUT)/$(CLOCK_PROFILE)
PCP5_RTL_FLAGS := -DPCP5_HIGH_CLOCK
PCP5_SPAN_FLAGS := -CFLAGS -DPCP5_SPAN_MACHINE_HZ=$(PCP5_MACHINE_HZ)
endif
X87 := ../fes-common/rtl/i386
FP_SOURCES := $(addprefix $(X87)/fes_x87_,pkg.sv fast.sv slow.sv core.sv round.sv trans_pkg.sv trans_rom.sv trans.sv)
RTL := rtl/pcp5_uv.sv rtl/pcp5_fp.sv rtl/pcp5_exec.sv
PAGING_RTL := $(addprefix $(X87)/,fes_i386_pkg.sv fes_i386_tlb.sv) rtl/pcp5_page_walk.sv rtl/pcp5_page_map.sv
.PHONY: sim quake-span bochs-lockstep at-fetch-timing

sim: $(OUT)/uv/Vpcp5_uv $(OUT)/exec/Vpcp5_exec $(OUT)/cache/Vpcp5_cached_exec $(OUT)/at/Vpcp5_at_memory scalar-fetch at-irq at-fetch-timing $(OUT)/divide/Vpcp5_divide page-walk page-map gate32 task32
	$(VERILATOR) $(PCP5_RTL_FLAGS) --lint-only --top-module pcp5_at_cpu $(PAGING_RTL) $(FP_SOURCES) $(RTL) $(addprefix rtl/pcp5_,divide.sv descriptor.sv gate32.sv task32.sv boot16.sv system_exec.sv ram.sv cached_exec.sv at_memory.sv at_cpu.sv)
	$<
	$(OUT)/exec/Vpcp5_exec
	$(OUT)/cache/Vpcp5_cached_exec
	$(OUT)/at/Vpcp5_at_memory
	$(OUT)/divide/Vpcp5_divide

quake-span: $(OUT)/exec/Vpcp5_exec $(OUT)/cache/Vpcp5_cached_exec
	@test -n "$(QUAKE_EXE)" || { echo 'Set QUAKE_EXE to the DOS benchmark pack QUAKE.EXE'; exit 1; }
	@printf '%s  %s\n' 7cdb244122cc607cc6f162524bfcac60f6d11d8ca2ff07473d6cd962311161fb "$(QUAKE_EXE)" | sha256sum -c -
	$< "$(QUAKE_EXE)"
	$(OUT)/cache/Vpcp5_cached_exec "$(QUAKE_EXE)"

$(OUT)/exec/Vpcp5_exec: $(FP_SOURCES) $(RTL) sim/exec_tb.cpp sim/span_fixture.h Makefile
	mkdir -p $(OUT)/exec
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_exec \
	    --Mdir $(OUT)/exec $(FP_SOURCES) $(RTL) $(abspath sim/exec_tb.cpp)

$(OUT)/uv/Vpcp5_uv: rtl/pcp5_uv.sv sim/uv_tb.cpp sim/uv_sim.h Makefile
	mkdir -p $(OUT)/uv
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_uv \
	    --Mdir $(OUT)/uv $< $(abspath sim/uv_tb.cpp)

$(OUT)/cache/Vpcp5_cached_exec: $(FP_SOURCES) $(RTL) rtl/pcp5_ram.sv rtl/pcp5_cached_exec.sv sim/cache_tb.cpp sim/span_fixture.h Makefile
	mkdir -p $(OUT)/cache
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_cached_exec \
	    --Mdir $(OUT)/cache $(FP_SOURCES) $(RTL) rtl/pcp5_ram.sv rtl/pcp5_cached_exec.sv $(abspath sim/cache_tb.cpp)

$(OUT)/at/Vpcp5_at_memory: $(PAGING_RTL) rtl/pcp5_ram.sv rtl/pcp5_cached_exec.sv rtl/pcp5_at_memory.sv sim/at_memory_peek.vlt sim/at_memory_tb.cpp Makefile
	mkdir -p $(OUT)/at
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_at_memory \
	    --Mdir $(OUT)/at $(filter %.vlt,$^) $(filter %.sv,$^) $(abspath sim/at_memory_tb.cpp)

at-fetch-timing: $(OUT)/at-fetch-timing/Vpcp5_at_memory
	$<

$(OUT)/at-fetch-timing/Vpcp5_at_memory: $(PAGING_RTL) rtl/pcp5_ram.sv rtl/pcp5_cached_exec.sv rtl/pcp5_at_memory.sv sim/at_fetch_timing_tb.cpp Makefile
	mkdir -p $(OUT)/at-fetch-timing
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_at_memory \
	    "-GFETCH_PIPELINE=1'b1" --Mdir $(OUT)/at-fetch-timing $(filter %.sv,$^) $(abspath sim/at_fetch_timing_tb.cpp)

$(OUT)/divide/Vpcp5_divide: rtl/pcp5_divide.sv sim/divide_tb.cpp Makefile
	mkdir -p $(OUT)/divide
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module pcp5_divide \
	    --Mdir $(OUT)/divide $< $(abspath sim/divide_tb.cpp)

.PHONY: at-irq
at-irq: $(OUT)/at-irq/Vat_irq_probe
	$<

$(OUT)/at-irq/Vat_irq_probe: $(PAGING_RTL) $(FP_SOURCES) $(RTL) $(addprefix rtl/pcp5_,divide.sv descriptor.sv gate32.sv task32.sv boot16.sv system_exec.sv ram.sv cached_exec.sv at_memory.sv at_cpu.sv) \
        ../fes-pc386/rtl/pc386_io.sv ../fes-pc386/rtl/pc386_pic.sv $(wildcard ../fes-common/vendor/kf8259/*.sv*) \
        ../fes-pc386/sim/pc386.vlt sim/at_irq_probe.sv sim/at_irq_tb.cpp Makefile
	mkdir -p $(OUT)/at-irq
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 --top-module at_irq_probe \
	    -I../fes-common/vendor/kf8259 --Mdir $(OUT)/at-irq $(filter %.vlt,$^) $(filter %.sv,$^) $(abspath sim/at_irq_tb.cpp)

bochs-lockstep:
	python3 sim/bochs5.py $(BOCHS_ARGS)

.PHONY: scalar-fetch
scalar-fetch: $(OUT)/scalar-fetch/Vscalar_fetch_tb
	@set -e; for test in a20 tail partial growth io memory; do $< +case=$$test; done

$(OUT)/scalar-fetch/Vscalar_fetch_tb: $(FP_SOURCES) $(RTL) rtl/pcp5_divide.sv rtl/pcp5_descriptor.sv rtl/pcp5_gate32.sv rtl/pcp5_task32.sv rtl/pcp5_boot16.sv rtl/pcp5_system_exec.sv rtl/pcp5_cached_exec.sv sim/scalar_fetch_tb.sv Makefile
	mkdir -p $(OUT)/scalar-fetch
	$(VERILATOR) $(PCP5_RTL_FLAGS) --binary --timing -j $(JOBS) -O2 --top-module scalar_fetch_tb \
	    --Mdir $(OUT)/scalar-fetch $(filter %.sv,$^)

.PHONY: quake-at-span quake-at-span16 quake-at-span16-flat
quake-at-span quake-at-span16 quake-at-span16-flat: $(OUT)/at-span/Vat_span_probe
	@test -n "$(QUAKE_EXE)" || { echo 'Set QUAKE_EXE to the DOS benchmark pack QUAKE.EXE'; exit 1; }
	@printf '%s  %s\n' 7cdb244122cc607cc6f162524bfcac60f6d11d8ca2ff07473d6cd962311161fb "$(QUAKE_EXE)" | sha256sum -c -
	$< "$(QUAKE_EXE)" $(patsubst quake-at-%,--%,$(filter quake-at-span16 quake-at-span16-flat,$@)) $(SPAN_REPLAY_FLAGS)

$(OUT)/at-span/Vat_span_probe: $(PAGING_RTL) $(FP_SOURCES) $(RTL) $(addprefix rtl/pcp5_,divide.sv descriptor.sv gate32.sv task32.sv boot16.sv system_exec.sv ram.sv cached_exec.sv at_memory.sv at_cpu.sv) $(addprefix ../fes-pc386/rtl/pc386_,rate.sv kbc.sv sysctl.sv ram.sv io.sv ata.sv vga_scanout.sv vga.sv) sim/pcp5_boot_probe.sv sim/at_span_probe.sv sim/at_span_tb.cpp sim/span_fixture.h sim/span16_fixture.h Makefile
	mkdir -p $(OUT)/at-span
	$(VERILATOR) $(PCP5_RTL_FLAGS) --cc --exe --build -j $(JOBS) -O2 $(SPAN_PROBE_FLAGS) $(PCP5_SPAN_FLAGS) --top-module at_span_probe \
	    -I../fes-common/generated --Mdir $(OUT)/at-span $(filter %.sv,$^) $(abspath sim/at_span_tb.cpp)

.PHONY: page-walk
page-walk: $(OUT)/page-walk/Vpage_walk_tb
	$<

$(OUT)/page-walk/Vpage_walk_tb: rtl/pcp5_page_walk.sv sim/page_walk_tb.sv
	mkdir -p $(OUT)/page-walk
	$(VERILATOR) $(PCP5_RTL_FLAGS) --binary --timing --assert -j $(JOBS) -O2 --top-module page_walk_tb \
	    --Mdir $(OUT)/page-walk $^

.PHONY: page-map
page-map: $(OUT)/page-map/Vpage_map_tb
	$<

$(OUT)/page-map/Vpage_map_tb: $(addprefix $(X87)/,fes_i386_pkg.sv fes_i386_tlb.sv) rtl/pcp5_page_walk.sv rtl/pcp5_page_map.sv sim/page_map_tb.sv
	mkdir -p $(OUT)/page-map
	$(VERILATOR) $(PCP5_RTL_FLAGS) --binary --timing --assert -j $(JOBS) -O2 --top-module page_map_tb \
	    --Mdir $(OUT)/page-map $^


.PHONY: gate32
gate32: $(OUT)/gate32/Vgate32_tb
	$<

$(OUT)/gate32/Vgate32_tb: rtl/pcp5_descriptor.sv rtl/pcp5_gate32.sv sim/gate32_tb.sv
	mkdir -p $(OUT)/gate32
	$(VERILATOR) $(PCP5_RTL_FLAGS) --binary --timing --assert -j $(JOBS) -O2 --top-module gate32_tb \
	    --Mdir $(OUT)/gate32 $^

.PHONY: task32
task32: $(OUT)/task32/Vtask32_tb
	$<

$(OUT)/task32/Vtask32_tb: rtl/pcp5_task32.sv sim/task32_tb.sv
	mkdir -p $(OUT)/task32
	$(VERILATOR) $(PCP5_RTL_FLAGS) --binary --timing --assert -j $(JOBS) -O2 --top-module task32_tb \
	    --Mdir $(OUT)/task32 $^
