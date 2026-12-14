from fitted_profile import *
import tempfile
def run():
    source=P/'fes_mailbox/fes_de25_min_scanout.v'
    assert sha(source)=='4d08cf3517e291639df4c4a1744bf3bc518a05bfe5f6b211dc0d36a3507e1f06'
    rtl=source.read_text()
    assert rtl.count('endmodule')==1
    # Pixel data does not feed control. Overapproximate read data and retain
    # the complete request, pointer, raster, drain and event logic.
    for pattern,value in [(r'^.*reg .*fifo_mem .*;$','    (* anyseq *) wire [127:0] arbitrary_read;'),
                          (r'^.*fifo_mem.*<= avm_readdata;$',''),(r'ram_q <= fifo_mem.*;','ram_q <= arbitrary_read;')]:
        rtl,n=re.subn(pattern,value,rtl,flags=re.M)
        assert n==1
    assert 'fifo_mem' not in rtl
    rtl=rtl.replace('endmodule',Path(__file__).with_name('local.sv').read_text())
    with tempfile.TemporaryDirectory(dir='/tmp') as tmp:
        design=Path(tmp)/'proof.sv'
        script=f'read_verilog -sv -formal -I{source.parent} {design}; hierarchy -check -top fes_de25_min_scanout; proc; delete -output o:*; setattr -unset init w:*; opt_clean -purge; async2sync; opt; memory_map; opt; check -assert; stat; sat -verify -prove-asserts -seq 6 -prove-skip 5'
        for old,new in [('', ''),('frame_end_fire <= frame_end_edge;', 'frame_end_fire <= !frame_end_edge;'),("wr_gray_sys <= bin2gray(wr_bin_sys + 1'b1);","wr_gray_sys <= wr_bin_sys + 1'b1;")]:
            assert not old or rtl.count(old)==1
            design.write_text(rtl.replace(old,new) if old else rtl)
            p=subprocess.run(['yosys','-Q','-T','-p',script],text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=80)
            assert p.stdout.count('Import proof for assert:')==19,p.stdout[-250:]
            if not old:
                assert p.returncode==0 and 'SAT proof finished - no model found: SUCCESS!' in p.stdout,p.stdout[-250:]
            else:
                assert p.returncode!=0 and 'SAT proof finished - model found: FAIL!' in p.stdout,p.stdout[-250:]
    return dict(local_properties=19,negative_controls=2,steps=6)
