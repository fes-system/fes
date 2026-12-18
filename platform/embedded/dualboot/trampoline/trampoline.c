/* SPDX-License-Identifier: BSD-3-Clause */
#include "trampoline_core.h"
#include "trampoline_splash.h"
#include "nano_firmware_ram.h"
#include <stddef.h>
#include <stdint.h>

#define PSCI_VERSION      0x84000000UL
#define PSCI_SYSTEM_RESET 0x84000009UL

#define UART1_THR   0x10C02100UL
#define UART1_LSR   0x10C02114UL
#define UART1_POLLS 100000U

struct trap_frame {
	uint64_t x[32];
};

extern void trampoline_branch_bl31(uint64_t target, uint64_t g_x0,
				   uint64_t g_x1, uint64_t g_x2,
				   uint64_t g_x3, uint64_t g_x4,
				   const uint64_t *sysregs)
	__attribute__((noreturn));
extern void trampoline_park(void) __attribute__((noreturn));

static inline uint32_t mmio_read32(uintptr_t addr)
{
	return *(const volatile uint32_t *)addr;
}

static inline uint16_t mmio_read16(uintptr_t addr)
{
	return *(const volatile uint16_t *)addr;
}

static inline void mmio_write32(uintptr_t addr, uint32_t v)
{
	*(volatile uint32_t *)addr = v;
}

static inline void mmio_write16(uintptr_t addr, uint16_t v)
{
	*(volatile uint16_t *)addr = v;
}

static inline void wait_10us(void)
{
	uint64_t freq, start, now, ticks;
	__asm__ __volatile__("mrs %0, cntfrq_el0" : "=r"(freq));
	if (freq == 0) {
		freq = 400000000ULL;
	}
	ticks = freq / 100000ULL;
	if (ticks == 0) {
		ticks = 1ULL;
	}
	__asm__ __volatile__("isb\n\tmrs %0, cntpct_el0" : "=r"(start));
	do {
		__asm__ __volatile__("mrs %0, cntpct_el0" : "=r"(now));
	} while ((uint64_t)(now - start) < ticks);
}

#define FES_COLD_READ32(a)     mmio_read32((uintptr_t)(a))
#define FES_COLD_READ16(a)     mmio_read16((uintptr_t)(a))
#define FES_COLD_WRITE32(a, v) mmio_write32((uintptr_t)(a), (uint32_t)(v))
#define FES_COLD_WRITE16(a, v) mmio_write16((uintptr_t)(a), (uint16_t)(v))
#define FES_COLD_BARRIER()     __asm__ __volatile__("dsb sy" ::: "memory")
#define FES_COLD_WAIT()        wait_10us()
#include "nano_cold_mmio.inc"

__attribute__((optimize("no-tree-loop-distribute-patterns")))
void *memcpy(void *dst, const void *src, size_t n)
{
	uint8_t *d = (uint8_t *)dst;
	const uint8_t *s = (const uint8_t *)src;
	for (size_t i = 0; i < n; i++) {
		d[i] = s[i];
	}
	return dst;
}

__attribute__((optimize("no-tree-loop-distribute-patterns")))
void *memset(void *dst, int c, size_t n)
{
	uint8_t *d = (uint8_t *)dst;
	uint8_t v = (uint8_t)c;
	for (size_t i = 0; i < n; i++) {
		d[i] = v;
	}
	return dst;
}

__attribute__((optimize("no-tree-loop-distribute-patterns")))
int memcmp(const void *a, const void *b, size_t n)
{
	const uint8_t *pa = (const uint8_t *)a;
	const uint8_t *pb = (const uint8_t *)b;
	for (size_t i = 0; i < n; i++) {
		if (pa[i] != pb[i]) {
			return pa[i] < pb[i] ? -1 : 1;
		}
	}
	return 0;
}

static void uart_putc(unsigned char ch)
{
	for (unsigned i = 0; i < UART1_POLLS; i++) {
		uint32_t lsr = mmio_read32((uintptr_t)UART1_LSR);
		if (lsr == 0xffffffffU) {
			return;
		}
		if (lsr & 0x20U) {
			mmio_write32((uintptr_t)UART1_THR, (uint32_t)ch);
			return;
		}
	}
}

static void uart_puts(const char *s)
{
	for (unsigned i = 0; s && s[i] && i < 256U; i++) {
		if (s[i] == '\n') {
			uart_putc('\r');
		}
		uart_putc((unsigned char)s[i]);
	}
}

static void uart_puthex32(uint32_t v)
{
	static const char hex[] = "0123456789abcdef";
	for (int shift = 28; shift >= 0; shift -= 4) {
		uart_putc((unsigned char)hex[(v >> (unsigned)shift) & 0xfU]);
	}
}

static void uart_putkv(const char *k, uint32_t v)
{
	uart_puts(k);
	uart_puthex32(v);
}

struct trampoline_state {
	struct fes_nano_cold cold;
	uint64_t saved_x0;
	uint64_t saved_x1;
	uint64_t saved_sysregs[5]; /* scr, cptr, vbar, icc_sre, mdcr */
	unsigned cold_ready;
	unsigned boot_kind;
	unsigned params_saved;
	uint64_t extra_addr;
	size_t extra_len;
	uint8_t saved_bss[FES_DUALBOOT_PARAMS_SAVE_MAX];
	uint8_t saved_extra[512];
};

static struct trampoline_state g_state __attribute__((aligned(16)));

uint64_t trampoline_ocram_init(uint64_t x0, uint64_t x1, const uint64_t *sysregs)
{
	static const uint8_t placeholder_chain[32] = {1};
	uint64_t mpidr;
	__asm__ __volatile__("mrs %0, mpidr_el1" : "=r"(mpidr));
	unsigned core = (unsigned)((mpidr >> 8) & 0xffU);

	memset(&g_state, 0, sizeof(g_state));
	g_state.saved_x0 = x0;
	g_state.saved_x1 = x1;
	for (unsigned i = 0; i < 5U; i++) {
		g_state.saved_sysregs[i] = sysregs[i];
	}
	if ((x0 & 7ULL) == 0 && x0 >= FES_DUALBOOT_PARAMS_MIN &&
	    x0 <= FES_DUALBOOT_PARAMS_MAX) {
		memcpy(g_state.saved_bss,
		       (const void *)(uintptr_t)FES_DUALBOOT_PARAMS_MIN,
		       sizeof(g_state.saved_bss));
		if (x0 >= FES_DUALBOOT_PARAMS_MIN + sizeof(g_state.saved_bss)) {
			size_t avail = (size_t)(0xC0000000ULL - x0);
			if (avail > sizeof(g_state.saved_extra)) {
				avail = sizeof(g_state.saved_extra);
			}
			g_state.extra_addr = x0;
			g_state.extra_len = avail;
			memcpy(g_state.saved_extra, (const void *)(uintptr_t)x0,
			       avail);
		}
		g_state.params_saved = 1U;
	}
	if (fes_nano_cold_begin(&g_state.cold, fes_cold_hw_ops(),
				placeholder_chain, 1ULL, 1ULL, core) == 0) {
		g_state.cold_ready = 1U;
		g_state.boot_kind = g_state.cold.record.first.boot_kind;
	} else {
		g_state.cold_ready = 0U;
		g_state.boot_kind = g_state.cold.record.first.boot_kind;
		const struct fes_nano_cold_sample *s = &g_state.cold.record.first;
		uart_puts("FES_DUALBOOT_TRAMPOLINE COLD_FAIL");
		uart_putkv(" cause=", s->cause);
		uart_putkv(" per0=", s->per0);
		uart_putkv(" brg=", s->bridge);
		uart_putkv(" cpus=", s->cpus);
		uart_putkv(" rel=", s->release);
		uart_putkv(" kind=", s->boot_kind);
		uart_puts("\n");
	}
	uart_puts("FES_DUALBOOT_TRAMPOLINE READY\n");
	return FES_DUALBOOT_UBOOT_ADDR;
}

static unsigned handle_exec(uint64_t req_addr)
{
	struct fes_dualboot_exec_req req;
	if ((req_addr & 7ULL) != 0 ||
	    req_addr < FES_DUALBOOT_STAGE_MIN ||
	    sizeof(req) > FES_DUALBOOT_STAGE_MAX - req_addr) {
		return FES_DUALBOOT_ERR_RANGE;
	}
	memcpy(&req, (const void *)(uintptr_t)req_addr, sizeof(req));

	uint32_t fdt_magic = 0;
	if (req.fdt_size >= 4U && (req.fdt_src & 3ULL) == 0 &&
	    req.fdt_src >= FES_DUALBOOT_STAGE_MIN &&
	    req.fdt_size <= FES_DUALBOOT_STAGE_MAX - req.fdt_src) {
		const uint8_t *fp = (const uint8_t *)(uintptr_t)req.fdt_src;
		fdt_magic = ((uint32_t)fp[0] << 24) | ((uint32_t)fp[1] << 16) |
			    ((uint32_t)fp[2] << 8) | (uint32_t)fp[3];
	}

	if (req.mode == FES_DUALBOOT_MODE_LINUX) {
		unsigned err = fes_dualboot_validate_exec_req(
			&req, g_state.cold_ready, fdt_magic);
		if (err != 0) {
			return err;
		}
		memcpy((void *)(uintptr_t)FES_DUALBOOT_ATF_ADDR,
		       (const void *)(uintptr_t)req.atf_src,
		       (size_t)req.atf_size);
		memcpy((void *)(uintptr_t)FES_DUALBOOT_UBOOT_ADDR,
		       (const void *)(uintptr_t)req.uboot_src,
		       (size_t)req.uboot_size);
		uint64_t fdt_dst = FES_DUALBOOT_UBOOT_ADDR +
				   ((req.uboot_size + 7ULL) & ~7ULL);
		uint64_t pad = fdt_dst - (FES_DUALBOOT_UBOOT_ADDR + req.uboot_size);
		if (pad > 0) {
			memset((void *)(uintptr_t)(FES_DUALBOOT_UBOOT_ADDR + req.uboot_size),
			       0, (size_t)pad);
		}
		memcpy((void *)(uintptr_t)fdt_dst,
		       (const void *)(uintptr_t)req.fdt_src,
		       (size_t)req.fdt_size);
		if (g_state.params_saved) {
			memcpy((void *)(uintptr_t)FES_DUALBOOT_PARAMS_MIN,
			       g_state.saved_bss, sizeof(g_state.saved_bss));
			if (g_state.extra_len > 0) {
				memcpy((void *)(uintptr_t)g_state.extra_addr,
				       g_state.saved_extra, g_state.extra_len);
			}
		}
		uart_puts("FES_DUALBOOT_TRAMPOLINE EXEC linux\n");
		trampoline_branch_bl31(FES_DUALBOOT_ATF_ADDR,
				       g_state.saved_x0, g_state.saved_x1,
				       0ULL, 0ULL, 0ULL, g_state.saved_sysregs);
	}

	if (req.mode == FES_DUALBOOT_MODE_TAMAGO) {
		if (!g_state.params_saved) {
			return FES_DUALBOOT_ERR_INVALID;
		}
		uint64_t epoch;
		__asm__ __volatile__("mrs %0, cntpct_el0" : "=r"(epoch));
		struct fes_nano_cold_record *cold_out =
			(struct fes_nano_cold_record *)(uintptr_t)
				FES_DUALBOOT_COLD_RECORD_ADDR;
		unsigned err = fes_dualboot_prepare_tamago(
			&req, g_state.cold_ready, fdt_magic,
			(const uint8_t *)(uintptr_t)req.atf_src,
			(const uint8_t *)(uintptr_t)req.entry_src,
			epoch, &g_state.cold, cold_out);
		if (err != 0) {
			return err;
		}
		memcpy((void *)(uintptr_t)FES_DUALBOOT_ATF_ADDR,
		       (const void *)(uintptr_t)req.atf_src,
		       (size_t)req.atf_size);
		memcpy((void *)(uintptr_t)FES_DUALBOOT_UBOOT_ADDR,
		       (const void *)(uintptr_t)req.uboot_src,
		       (size_t)req.uboot_size);
		uint64_t fdt_dst = FES_DUALBOOT_UBOOT_ADDR +
				   ((req.uboot_size + 7ULL) & ~7ULL);
		uint64_t pad = fdt_dst - (FES_DUALBOOT_UBOOT_ADDR + req.uboot_size);
		if (pad > 0) {
			memset((void *)(uintptr_t)(FES_DUALBOOT_UBOOT_ADDR + req.uboot_size),
			       0, (size_t)pad);
		}
		memcpy((void *)(uintptr_t)fdt_dst,
		       (const void *)(uintptr_t)req.fdt_src,
		       (size_t)req.fdt_size);
		memcpy((void *)(uintptr_t)FES_DUALBOOT_ENTRY_ADDR,
		       (const void *)(uintptr_t)req.entry_src,
		       (size_t)req.entry_size);
		memcpy((void *)(uintptr_t)FES_DUALBOOT_PARAMS_MIN,
		       g_state.saved_bss, sizeof(g_state.saved_bss));
		if (g_state.extra_len > 0) {
			memcpy((void *)(uintptr_t)g_state.extra_addr,
			       g_state.saved_extra, g_state.extra_len);
		}

		/* Re-hash loaded DDR bytes directly at destination before branch. */
		uint8_t digest[32];
		fes_dualboot_sha256((const uint8_t *)(uintptr_t)FES_DUALBOOT_ATF_ADDR,
				    (size_t)req.atf_size, digest);
		if (memcmp(digest, req.atf_sha256, 32U) != 0) {
			uart_puts("FES_DUALBOOT_TRAMPOLINE REJECT atf_copy\n");
			trampoline_park();
		}
		fes_dualboot_sha256((const uint8_t *)(uintptr_t)FES_DUALBOOT_ENTRY_ADDR,
				    (size_t)req.entry_size, digest);
		if (memcmp(digest, req.entry_sha256, 32U) != 0) {
			uart_puts("FES_DUALBOOT_TRAMPOLINE REJECT entry_copy\n");
			trampoline_park();
		}
		uart_puts("FES_DUALBOOT_TRAMPOLINE EXEC tamago\n");
		uint64_t ram_cookie = req.firmware_ocram ? FES_NANO_FW_RAM_COOKIE : 0ULL;
		trampoline_branch_bl31(FES_DUALBOOT_ATF_ADDR,
				       g_state.saved_x0, 0ULL,
				       FES_DUALBOOT_COLD_RECORD_ADDR,
				       FES_NANO_COLD_COOKIE,
				       ram_cookie,
				       g_state.saved_sysregs);
	}

	return FES_DUALBOOT_ERR_INVALID;
}

static uint32_t splash_read32(void *ctx, uintptr_t addr)
{
	(void)ctx;
	return mmio_read32(addr);
}

static void splash_write32(void *ctx, uintptr_t addr, uint32_t val)
{
	(void)ctx;
	mmio_write32(addr, val);
}

static void splash_barrier(void *ctx)
{
	(void)ctx;
	FES_COLD_BARRIER();
}

static void splash_wait_10us(void *ctx)
{
	(void)ctx;
	wait_10us();
}

static struct fes_dualboot_sdm_io fes_splash_hw_ops(void)
{
	return (struct fes_dualboot_sdm_io){
		0, splash_read32, splash_write32, splash_barrier, splash_wait_10us,
	};
}

void trampoline_smc_handler(struct trap_frame *tf)
{
	uint64_t fid = tf->x[0];
	switch (fid) {
	case PSCI_VERSION:
		tf->x[0] = 0x00010001ULL;
		return;
	case PSCI_SYSTEM_RESET:
		uart_puts("FES_DUALBOOT_TRAMPOLINE PSCI_SYSTEM_RESET parked\n");
		trampoline_park();
	case FES_DUALBOOT_SMC_QUERY:
		tf->x[0] = 0ULL;
		tf->x[1] = ((uint64_t)FES_DUALBOOT_ABI_VERSION << 32) |
			   (uint64_t)FES_DUALBOOT_MAGIC;
		tf->x[2] = (uint64_t)g_state.cold_ready;
		tf->x[3] = (uint64_t)g_state.boot_kind;
		return;
	case FES_DUALBOOT_SMC_EXEC: {
		unsigned err = handle_exec(tf->x[1]);
		tf->x[0] = (uint64_t)err;
		tf->x[1] = 0ULL;
		tf->x[2] = 0ULL;
		tf->x[3] = 0ULL;
		return;
	}
	case FES_DUALBOOT_SMC_SPLASH: {
		struct fes_dualboot_sdm_io sdm_io = fes_splash_hw_ops();
		unsigned err = fes_dualboot_load_splash(tf->x[1], tf->x[2], &sdm_io);
		if (err == 0U) {
			uart_puts("FES_DUALBOOT_TRAMPOLINE SPLASH ok\n");
		} else {
			uart_putkv("FES_DUALBOOT_TRAMPOLINE SPLASH err=", err);
			uart_puts("\n");
		}
		tf->x[0] = (uint64_t)err;
		tf->x[1] = 0ULL;
		tf->x[2] = 0ULL;
		tf->x[3] = 0ULL;
		return;
	}
	default:
		tf->x[0] = (uint64_t)-1LL;
		return;
	}
}
