// Test model for the explicit, clock-0, dual-port GD-ROM M20K slice only.
/* verilator lint_off UNUSEDSIGNAL */
/* verilator lint_off UNUSEDPARAM */
module altsyncram #(
 parameter intended_device_family="", ram_block_type="", operation_mode="", lpm_type="",
 parameter width_a=32,widthad_a=4,numwords_a=16,width_byteena_a=1,
 parameter width_b=32,widthad_b=4,numwords_b=16,width_byteena_b=1,
 parameter address_reg_b="",rdcontrol_reg_b="",outdata_reg_a="",outdata_reg_b="",
 parameter outdata_aclr_a="",outdata_aclr_b="",clock_enable_input_a="",clock_enable_input_b="",
 parameter clock_enable_output_a="",clock_enable_output_b="",power_up_uninitialized="",
 parameter read_during_write_mode_mixed_ports=""
)(input logic clock0,clock1,wren_a,rden_a,wren_b,rden_b,aclr0,aclr1,addressstall_a,addressstall_b,
 input logic byteena_a,byteena_b,clocken0,clocken1,clocken2,clocken3,
 input logic [widthad_a-1:0] address_a,input logic [widthad_b-1:0] address_b,
 input logic [width_a-1:0] data_a,input logic [width_b-1:0] data_b,
 output logic [width_a-1:0] q_a,output wire [width_b-1:0] q_b,output logic [2:0] eccstatus);
 localparam integer RATIO=width_a/width_b, LSB=$clog2(RATIO);
 logic [width_a-1:0] storage [numwords_a];
 logic [widthad_b-1:0] read_address;
 initial begin
  assert(intended_device_family=="Agilex 5"&&ram_block_type=="M20K"&&operation_mode=="DUAL_PORT"&&lpm_type=="altsyncram");
  assert(width_a==32&&widthad_a==4&&numwords_a==16);
  assert(width_b inside {8,16,32} && widthad_b == widthad_a+LSB && numwords_b == numwords_a*RATIO);
  assert(address_reg_b=="CLOCK0"&&rdcontrol_reg_b=="CLOCK0"&&outdata_reg_b=="UNREGISTERED"&&read_during_write_mode_mixed_ports=="DONT_CARE");
 end
 always @(posedge clock0) begin
  assert(clock1 && !wren_b && rden_a && rden_b && !aclr0 && !aclr1 && !addressstall_a && !addressstall_b);
  assert(byteena_a && byteena_b && clocken0 && clocken1 && clocken2 && clocken3 && data_b == 0);
  assert(!wren_a||address_a!=widthad_a'(address_b>>LSB));
  if(wren_a)storage[address_a]<=data_a;
  if(rden_b)read_address<=address_b;
 end
 // Deliberately allow an idle/publication clock to change this output. The
 // wave wrapper must not rely on retention in the primitive outside a read.
 assign q_b=storage[widthad_a'(read_address>>LSB)]
                   [(integer'(read_address)%RATIO)*width_b +: width_b];
 assign q_a='0;
 assign eccstatus='0;
endmodule
/* verilator lint_on UNUSEDPARAM */
/* verilator lint_on UNUSEDSIGNAL */
