// SPDX-License-Identifier: GPL-2.0
// The actual buffer size, send and write functions are included below; the service returns each buffer on a claim.
#include <assert.h>
#include <errno.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#ifndef CONFIG_FES_DE25_DMA_PLATFORM
#define CONFIG_FES_DE25_DMA_PLATFORM 1
#endif
#define IS_ENABLED(x) (x)
#define SZ_512K 0x80000
#define SZ_4M 0x400000
#define SVC_BUF_LOCK 0
#define S10_BUFFER_TIMEOUT 5UL
#define time_after_eq(a,b) ((long)((a) - (b)) >= 0)
#define min(a,b) ((a) < (b) ? (a) : (b))
#define SVC_STATUS_BUFFER_DONE 0
#define SVC_STATUS_BUFFER_SUBMITTED 1
#define SVC_STATUS_ERROR 2
#define COMMAND_RECONFIG_DATA_SUBMIT 2
#define COMMAND_RECONFIG_DATA_CLAIM 3
#define DMA_TO_DEVICE 1
#define dev_err(dev, ...) ((void)(dev))
typedef uint64_t dma_addr_t;
typedef unsigned int uint, u32;
struct device { int unused; };
struct completion { int unused; };
struct fpga_manager { void *priv; };
#include "buffer-size.h"
struct s10_svc_buf { char *buf; dma_addr_t dma_addr; unsigned long lock; };
struct s10_priv { struct { struct device *dev; } client; struct completion status_return_completion; struct s10_svc_buf svc_bufs[NUM_SVC_BUFS]; unsigned long status; void *chan; bool is_smmu_enabled; bool config_active; bool config_uncertain; unsigned long write_deadline; };
static struct s10_priv priv;
static unsigned long jiffies;
static unsigned int submissions, claims, barriers, mappings;
static char *taken;
static size_t taken_bytes;
static void reinit_completion(struct completion *c) { (void)c; }
static long wait_for_completion_timeout(struct completion *c, unsigned long timeout) { (void)c; return timeout; }
static bool test_and_clear_bit(int n, unsigned long *bits) { bool v = *bits & (1UL << n); *bits &= ~(1UL << n); return v; }
static bool test_and_set_bit_lock(int n, unsigned long *bits) { bool v = *bits & (1UL << n); *bits |= 1UL << n; return v; }
static void clear_bit_unlock(int n, unsigned long *bits) { *bits &= ~(1UL << n); }
static void dma_wmb(void) { barriers++; }
static dma_addr_t dma_map_single(struct device *dev, void *p, size_t size, int way) { (void)dev; (void)p; (void)size; (void)way; mappings++; return 0x1000; }
static void stratix10_svc_done(void *chan) { (void)chan; abort(); }
static void s10_contain_failed_request(struct s10_priv *p) { (void)p; abort(); }
static void s10_receive_callback(void) {}
static int s10_svc_send_msg(struct s10_priv *p, int command, void *payload, u32 length, void (*callback)(void))
{
 (void)callback;
 if (command == COMMAND_RECONFIG_DATA_CLAIM) {
  claims++;
  for (int i = 0; i < NUM_SVC_BUFS; i++) p->svc_bufs[i].lock = 0;
  p->status |= 1UL << SVC_STATUS_BUFFER_DONE;
  return 0;
 }
 assert(command == COMMAND_RECONFIG_DATA_SUBMIT && length && length <= SVC_BUF_SIZE);
 memcpy(taken + taken_bytes, payload, length); taken_bytes += length; submissions++;
 p->status |= 1UL << SVC_STATUS_BUFFER_SUBMITTED;
 return 0;
}
static uint s10_get_unlocked_buffer_count(struct fpga_manager *mgr)
{
 struct s10_priv *p = mgr->priv; uint n = 0;
 for (int i = 0; i < NUM_SVC_BUFS; i++) n += !p->svc_bufs[i].lock;
 return n;
}
#include "buffer-function.c"
static void core(size_t bytes, unsigned int expected)
{
 struct fpga_manager manager = { &priv };
 char *data = malloc(bytes);
 taken = malloc(bytes); assert(data && taken);
 for (size_t i = 0; i < bytes; i++) data[i] = (char)(i ^ i >> 9 ^ i >> 17);
 submissions = claims = barriers = mappings = 0; taken_bytes = 0; jiffies = 0;
 priv.status = 0; priv.is_smmu_enabled = true; priv.config_active = true; priv.write_deadline = 30;
 assert(s10_ops_write(&manager, data, bytes) == 0);
 assert(taken_bytes == bytes && !memcmp(taken, data, bytes));
 assert(submissions == expected && claims == 1);
 assert(CONFIG_FES_DE25_DMA_PLATFORM ? barriers == submissions && !mappings : mappings == submissions && !barriers);
 printf("%zu bytes: %u submission%s\n", bytes, submissions, submissions == 1 ? "" : "s");
 free(data); free(taken);
}
int main(void)
{
 for (int i = 0; i < NUM_SVC_BUFS; i++) assert((priv.svc_bufs[i].buf = malloc(SVC_BUF_SIZE)));
#if CONFIG_FES_DE25_DMA_PLATFORM
 core(1, 1); core(SZ_512K + 1, 1); core(1294336, 1); core(4161536, 1); core(SZ_4M, 1);
 core(SZ_4M + 1, 2); core(NUM_SVC_BUFS * (size_t)SZ_4M, NUM_SVC_BUFS);
#else
 core(1, 1); core(SZ_512K, 1); core(SZ_512K + 1, 2); core(1294336, 3); core(NUM_SVC_BUFS * SZ_512K, NUM_SVC_BUFS);
#endif
 return 0;
}
