import hashlib
import json
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]

@unittest.skipUnless(shutil.which("cc"), "C compiler required")
class ServiceCoherentDMATests(unittest.TestCase):
    def test_actual_helper_faults_and_dma_window(self):
        patch = (ROOT / "image/kernel/de25-platform/permanent-suppliers.patch").read_text()
        marker = "+static int svc_alloc_coherent_memory("
        self.assertEqual(patch.count(marker), 1)
        lines = patch[patch.index(marker):].splitlines()
        body = []
        for line in lines:
            self.assertTrue(line.startswith("+"), "helper must be wholly source-bound in patch")
            body.append(line[1:])
            if line == "+}":
                break
        else:
            self.fail("unterminated coherent allocation helper")
        helper = "\n".join(body) + "\n"
        with tempfile.TemporaryDirectory() as tmp:
            source = pathlib.Path(tmp) / "check.c"
            binary = pathlib.Path(tmp) / "check"
            source.write_text(PRELUDE + helper + CASES)
            subprocess.run(["cc", "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
                            str(source), "-o", str(binary)], check=True, capture_output=True, timeout=30)
            result = subprocess.run([str(binary)], check=True, capture_output=True, text=True, timeout=10)
            self.assertIn("PASS twelve actual-helper", result.stdout)

    def test_coherent_buffer_virt_to_phys_guards(self):
        patch_path = ROOT / "image/kernel/de25-platform/permanent-suppliers.patch"
        source_json = json.loads((ROOT / "image/kernel/de25-platform/source.json").read_text())
        patch_bytes = patch_path.read_bytes()
        self.assertEqual(hashlib.sha256(patch_bytes).hexdigest(), source_json["patch_sha256"])

        patch = patch_bytes.decode()
        marker = "+static int svc_check_coherent_buffer_use("
        self.assertEqual(patch.count(marker), 1)
        lines = patch[patch.index(marker):].splitlines()
        body = []
        for line in lines:
            self.assertTrue(line.startswith("+"), "guard helper must be wholly source-bound in patch")
            body.append(line[1:])
            if line == "+}":
                break
        else:
            self.fail("unterminated coherent buffer guard helper")
        helper = "\n".join(body) + "\n"

        # Verify both send paths and stratix10_get_physical_address are wired up.
        self.assertIn("+	ret = svc_check_coherent_buffer_use(ctrl, p_msg, true);", patch)
        self.assertIn("+	ret = svc_check_coherent_buffer_use(chan ? chan->ctrl : NULL, p_msg,", patch)
        self.assertIn("+	if (ctrl->use_dma_mem) {", patch)

        with tempfile.TemporaryDirectory() as tmp:
            source = pathlib.Path(tmp) / "check_guard.c"
            binary = pathlib.Path(tmp) / "check_guard"
            source.write_text(GUARD_PRELUDE + helper + GUARD_CASES)
            subprocess.run(["cc", "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
                            str(source), "-o", str(binary)], check=True, capture_output=True, timeout=30)
            result = subprocess.run([str(binary)], check=True, capture_output=True, text=True, timeout=10)
            self.assertIn("PASS coherent-buffer virt_to_phys guard", result.stdout)

PRELUDE = r'''#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>
#include <stdio.h>
#include <errno.h>
#include <assert.h>
#include <string.h>
typedef uint64_t dma_addr_t;
#define DMA_BIT_MASK(n) ((UINT64_C(1)<<(n))-1)
#define PAGE_ALIGN(n) (((n)+4095)&~(size_t)4095)
#define GFP_KERNEL 0
struct stratix10_svc_controller {void *dev;};
struct stratix10_svc_data_mem {void *vaddr;uint64_t paddr;dma_addr_t dma_addr;size_t size;};
static unsigned allocs,frees;static size_t allocated,freed;static dma_addr_t address,freed_addr;static bool fail;static char storage;
static void *dma_alloc_coherent(void *dev,size_t size,dma_addr_t *addr,int flags){assert(dev==(void*)123&&flags==0);allocs++;allocated=size;*addr=address;return fail?NULL:&storage;}
static void dma_free_coherent(void *dev,size_t size,void *va,dma_addr_t addr){assert(dev==(void*)123&&va==&storage);frees++;freed=size;freed_addr=addr;}
'''

CASES = r'''
static void check(size_t size,dma_addr_t addr,bool failure,int expected,unsigned allocations,unsigned releases){
 struct stratix10_svc_controller ctrl={(void*)123};struct stratix10_svc_data_mem value,before;
 memset(&value,0x5a,sizeof(value));before=value;allocs=frees=0;address=addr;fail=failure;
 int result=svc_alloc_coherent_memory(&ctrl,&value,size);assert(result==expected&&allocs==allocations&&frees==releases);
 if(expected){assert(!memcmp(&value,&before,sizeof(value)));if(releases)assert(freed==PAGE_ALIGN(size)&&freed_addr==addr);}
 else{assert(value.vaddr==&storage&&value.paddr==addr&&value.dma_addr==addr&&value.size==PAGE_ALIGN(size)&&allocated==value.size);}
}
int main(void){
 check(0,0,false,-EINVAL,0,0);
 check(((size_t)1<<29)+1,0,false,-EINVAL,0,0);
 check((size_t)-1,0,false,-EINVAL,0,0);
 check(512*1024,0,false,0,1,0);
 check(1,0x1000,false,0,1,0);
 check(512*1024,0x1ff80000,false,0,1,0);
 check(8*1024*1024,0x1f800000,false,0,1,0);
 check(8*1024*1024,0x1f801000,false,-ERANGE,1,1);
 check(8192,0x1ffff000,false,-ERANGE,1,1);
 check(4096,0x20000000,false,-ERANGE,1,1);
 check(4096,UINT64_MAX-4095,false,-ERANGE,1,1);
 check(512*1024,0,true,-ENOMEM,1,0);
 puts("PASS twelve actual-helper allocation/fault/boundary cases; no physical DMA");return 0;
}
'''

GUARD_PRELUDE = r'''#include <stdbool.h>
#include <stddef.h>
#include <stdio.h>
#include <errno.h>
#include <assert.h>
#define COMMAND_MBOX_SEND_CMD 1
#define COMMAND_RECONFIG_DATA_SUBMIT 2
#define COMMAND_HWMON_READTEMP 3
struct stratix10_svc_controller { bool use_dma_mem; };
struct stratix10_svc_client_msg {
    int command;
    void *payload;
    void *payload_output;
};
'''

GUARD_CASES = r'''
int main(void) {
    char buf = 0;
    struct stratix10_svc_controller linear = { .use_dma_mem = false };
    struct stratix10_svc_controller coherent = { .use_dma_mem = true };

    /* use_dma_mem disabled: existing behavior unchanged */
    struct stratix10_svc_client_msg msg = { COMMAND_MBOX_SEND_CMD, &buf, &buf };
    assert(svc_check_coherent_buffer_use(&linear, &msg, true) == 0);
    assert(svc_check_coherent_buffer_use(&linear, &msg, false) == 0);

    /* NULL arguments pass through */
    assert(svc_check_coherent_buffer_use(NULL, &msg, true) == 0);
    assert(svc_check_coherent_buffer_use(&coherent, NULL, true) == 0);

    /* use_dma_mem enabled, async */
    struct stratix10_svc_client_msg hwmon = { COMMAND_HWMON_READTEMP, NULL, NULL };
    struct stratix10_svc_client_msg async_in = { COMMAND_HWMON_READTEMP, &buf, NULL };
    struct stratix10_svc_client_msg async_out = { COMMAND_HWMON_READTEMP, NULL, &buf };
    struct stratix10_svc_client_msg async_both = { COMMAND_HWMON_READTEMP, &buf, &buf };
    assert(svc_check_coherent_buffer_use(&coherent, &hwmon, true) == 0);
    assert(svc_check_coherent_buffer_use(&coherent, &async_in, true) == -EOPNOTSUPP);
    assert(svc_check_coherent_buffer_use(&coherent, &async_out, true) == -EOPNOTSUPP);
    assert(svc_check_coherent_buffer_use(&coherent, &async_both, true) == -EOPNOTSUPP);

    /* use_dma_mem enabled, sync */
    struct stratix10_svc_client_msg reconfig = { COMMAND_RECONFIG_DATA_SUBMIT, &buf, NULL };
    struct stratix10_svc_client_msg mbox_in = { COMMAND_MBOX_SEND_CMD, &buf, NULL };
    struct stratix10_svc_client_msg mbox_out = { COMMAND_MBOX_SEND_CMD, NULL, &buf };
    assert(svc_check_coherent_buffer_use(&coherent, &reconfig, false) == 0);
    assert(svc_check_coherent_buffer_use(&coherent, &mbox_in, false) == 0);
    assert(svc_check_coherent_buffer_use(&coherent, &mbox_out, false) == -EOPNOTSUPP);

    puts("PASS coherent-buffer virt_to_phys guard cases");
    return 0;
}
'''
