/* SPDX-License-Identifier: BSD-3-Clause */
/* Isolated PR partial-config SMC state inside socfpga_sip_svc.c.
 * Keeps request_type, fpga_config_buffers[], current_block and
 * fes_contained_transport_status untouched so SDM retained source state
 * remains idle and valid for subsequent full shutdown / MENU reloads. */
#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL
extern int fes_nano_pr_start_begin(void);
extern int fes_nano_pr_accept_write(uint64_t mem,uint64_t size);
extern void fes_nano_pr_finish(uint32_t status);

static struct {
    int current_block, current_buffer, max_blocks;
    uint32_t send_id, bytes_per_block, blocks_submitted;
    unsigned configuring;
    struct fpga_config_info buffers[FPGA_CONFIG_BUFFER_SIZE];
} fes_nano_pr_xfer __attribute__((section(".data.fes_nano_pr_xfer"))) = {0};

static int fes_nano_pr_buf_full(void)
{
    for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++)
        if(!fes_nano_pr_xfer.buffers[i].write_requested)return 0;
    return 1;
}

static int fes_nano_pr_sdm_write_buf(struct fpga_config_info *buffer)
{
    uint32_t args[3];
    while(fes_nano_pr_xfer.max_blocks>0 && buffer->size>buffer->size_written) {
        args[0]=(1U<<8);
        args[1]=buffer->addr+buffer->size_written;
        if(buffer->size-buffer->size_written<=(int)fes_nano_pr_xfer.bytes_per_block) {
            args[2]=buffer->size-buffer->size_written;
            fes_nano_pr_xfer.current_buffer=(fes_nano_pr_xfer.current_buffer+1)%FPGA_CONFIG_BUFFER_SIZE;
        } else {
            args[2]=fes_nano_pr_xfer.bytes_per_block;
        }
        int status=mailbox_send_cmd_async(&fes_nano_pr_xfer.send_id,MBOX_RECONFIG_DATA,args,3U,CMD_INDIRECT);
        if(status!=0)return INTEL_SIP_SMC_STATUS_ERROR;
        buffer->size_written+=args[2];
        buffer->subblocks_sent++;
        fes_nano_pr_xfer.max_blocks--;
    }
    return !fes_nano_pr_xfer.max_blocks;
}

static int fes_nano_pr_sdm_write_all(void)
{
    for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++) {
        int s=fes_nano_pr_sdm_write_buf(&fes_nano_pr_xfer.buffers[fes_nano_pr_xfer.current_buffer]);
        if(s==INTEL_SIP_SMC_STATUS_ERROR)return s;
        if(s!=0)break;
    }
    return 0;
}

static int fes_nano_pr_mark_completed(uint32_t *addr_done)
{
    for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++) {
        if(fes_nano_pr_xfer.buffers[i].block_number==fes_nano_pr_xfer.current_block) {
            fes_nano_pr_xfer.buffers[i].subblocks_sent--;
            if(fes_nano_pr_xfer.buffers[i].subblocks_sent==0 &&
               fes_nano_pr_xfer.buffers[i].size<=fes_nano_pr_xfer.buffers[i].size_written) {
                fes_nano_pr_xfer.buffers[i].write_requested=0;
                fes_nano_pr_xfer.current_block++;
                *addr_done=fes_nano_pr_xfer.buffers[i].addr;
                return 0;
            }
        }
    }
    return -1;
}

static void fes_nano_pr_abort(uint32_t code,uint64_t r[4])
{
    NOTICE("FES_NANO_PR_SMC_ABORT code=%u\n",code);
    fes_nano_pr_xfer.configuring=0;
    fes_nano_pr_finish(code);
    r[0]=code;r[1]=r[2]=r[3]=0;
}

static void fes_nano_pr_smc(uint32_t fid,uint64_t x1,uint64_t x2,uint64_t x3,uint64_t x4,uint64_t r[4])
{
    r[0]=INTEL_SIP_SMC_STATUS_REJECTED;r[1]=r[2]=r[3]=0;
    if(x3 || x4 || (fid!=INTEL_SIP_SMC_FPGA_CONFIG_WRITE && x2))return;
    if(fid==INTEL_SIP_SMC_FPGA_CONFIG_START) {
        if(x1!=FLAG_PARTIAL_CONFIG || request_type!=NO_REQUEST || fes_nano_pr_xfer.configuring) {
            r[0]=INTEL_SIP_SMC_STATUS_BUSY;return;
        }
        if(fes_nano_pr_start_begin()!=0) { fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return; }
        uint32_t argument=0x1U, response[3]={0};
        unsigned int resp_len=ARRAY_SIZE(response);
#if PLATFORM_MODEL == PLAT_SOCFPGA_AGILEX5
        intel_smmu_hps_remapper_init(0U);
#endif
        mailbox_clear_response();
        int status=mailbox_send_cmd(MBOX_JOB_ID,MBOX_CMD_CANCEL,NULL,0U,CMD_CASUAL,NULL,NULL);
        if(status<0) {
            NOTICE("FES_NANO_PR_SMC_START step=cancel status=%d\n",status);
            fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return;
        }
        /* PARTIAL_CONFIG sends MBOX_RECONFIG with zero arguments (size=0). */
        status=mailbox_send_cmd(MBOX_JOB_ID,MBOX_RECONFIG,&argument,0U,CMD_CASUAL,response,&resp_len);
        NOTICE("FES_NANO_PR_SMC_START status=%d resp_len=%u r0=%u r1=%u\n",
               status,resp_len,response[0],response[1]);
        if(status<0 || resp_len<2U || resp_len>ARRAY_SIZE(response) ||
           response[0]==0U || response[0]>INT32_MAX || response[1]==0U) {
            fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return;
        }
        memset(&fes_nano_pr_xfer,0,sizeof(fes_nano_pr_xfer));
        fes_nano_pr_xfer.max_blocks=(int)response[0];
        fes_nano_pr_xfer.bytes_per_block=response[1];
        fes_nano_pr_xfer.configuring=1;
        r[0]=INTEL_SIP_SMC_STATUS_OK;
        return;
    }
    if(!fes_nano_pr_xfer.configuring) { fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_REJECTED,r);return; }
    if(fid==INTEL_SIP_SMC_FPGA_CONFIG_WRITE) {
        if(fes_nano_pr_sdm_write_all()!=0) { fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return; }
        if(!is_address_in_ddr_range(x1,x2) || fes_nano_pr_buf_full()) {
            r[0]=INTEL_SIP_SMC_STATUS_REJECTED;return;
        }
        if(fes_nano_pr_accept_write(x1,x2)!=0) {
            fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_REJECTED,r);return;
        }
#if PLATFORM_MODEL == PLAT_SOCFPGA_AGILEX5
        intel_smmu_hps_remapper_init(&x1);
#endif
        for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++) {
            int j=(i+fes_nano_pr_xfer.current_buffer)%FPGA_CONFIG_BUFFER_SIZE;
            if(!fes_nano_pr_xfer.buffers[j].write_requested) {
                fes_nano_pr_xfer.buffers[j].addr=(uint32_t)x1;
                fes_nano_pr_xfer.buffers[j].size=(int)x2;
                fes_nano_pr_xfer.buffers[j].size_written=0;
                fes_nano_pr_xfer.buffers[j].write_requested=1;
                fes_nano_pr_xfer.buffers[j].block_number=(int)fes_nano_pr_xfer.blocks_submitted++;
                fes_nano_pr_xfer.buffers[j].subblocks_sent=0;
                break;
            }
        }
        r[0]=fes_nano_pr_buf_full() ? INTEL_SIP_SMC_STATUS_BUSY : INTEL_SIP_SMC_STATUS_OK;
        return;
    }
    if(fid==INTEL_SIP_SMC_FPGA_CONFIG_COMPLETED_WRITE) {
        if(x1)return;
        uint32_t count=0, id=0, addrs[3]={0};
        while(count<3U) {
            uint32_t resp_guard=0, resp_header=0;
            unsigned int resp_len=0;
            int status=mailbox_read_response_async(&id,&resp_header,&resp_guard,&resp_len,1);
            if(status==MBOX_NO_RESPONSE && resp_header==0U)break;
            if(status!=0) { fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return; }
            fes_nano_pr_xfer.max_blocks++;
            if(fes_nano_pr_mark_completed(&addrs[count])==0)count++;
            else break;
        }
        if(fes_nano_pr_sdm_write_all()!=0) { fes_nano_pr_abort(INTEL_SIP_SMC_STATUS_ERROR,r);return; }
        int all_done=1;
        for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++)
            if(fes_nano_pr_xfer.buffers[i].write_requested) { all_done=0;break; }
        if(count>0U) { r[0]=INTEL_SIP_SMC_STATUS_OK;r[1]=addrs[0];r[2]=addrs[1];r[3]=addrs[2];return; }
        r[0]=all_done ? INTEL_SIP_SMC_STATUS_OK : INTEL_SIP_SMC_STATUS_BUSY;
        return;
    }
    if(fid==INTEL_SIP_SMC_FPGA_CONFIG_ISDONE) {
        if(x1)return;
        for(int i=0;i<FPGA_CONFIG_BUFFER_SIZE;i++)
            if(fes_nano_pr_xfer.buffers[i].write_requested) { r[0]=INTEL_SIP_SMC_STATUS_BUSY;return; }
        uint32_t detail=0;
        uint32_t ret=intel_mailbox_get_config_status(MBOX_RECONFIG_STATUS,true,&detail);
        if(ret==MBOX_CFGSTAT_STATE_CONFIG) { r[0]=INTEL_SIP_SMC_STATUS_BUSY;return; }
        NOTICE("FES_NANO_PR_SMC_DONE ret=%u detail=%x\n",ret,detail);
        fes_nano_pr_xfer.configuring=0;
        fes_nano_pr_finish(ret);
        if(ret!=0U) {
            r[0]=INTEL_SIP_SMC_STATUS_ERROR;r[1]=detail;
            return;
        }
        r[0]=INTEL_SIP_SMC_STATUS_OK;r[1]=0;
        return;
    }
}
#endif
