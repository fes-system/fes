"""One-edge refinement of the two wave-service state machines on the 6d fit."""
from functools import cache
import re

from boards.de25nano.dreamcast.wet_area_netlist import need
from boards.de25nano.dreamcast.wet_wave_cdc import PREFIX, REQ_BRIDGE

BR = REQ_BRIDGE
LOOK = PREFIX + 'look|'
PHY = 'dreamcast_guest|wave_phy|controller|'
HOLLY = 'dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll~O_OUT_CLK1'
SD = 'CLOCK0_50~input_o'
HOST = ('IDLE','LOOKUP','WAIT_REPLY','RETURN','DRAIN')
MEM = ('SD_IDLE','ISSUE','READ','WRITE_ACK','WRITE_DRAIN','ACK')


def inspect(net):
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    def output(n):
        return net.cell(n)[2]['combout']
    def comb(n):
        return net.signal(output(n))
    # These are data/valid decisions made before the handshake. Explore both
    # values on every eligible cycle, including local hits with no SDRAM beat.
    for name in ('started~1xsyn','i3310'):
        net.cutpoints[output(BR+name)] = name
    net.signal.cache_clear()
    host = {s:BR+'host_state.'+s for s in HOST}
    mem = {s:BR+'sd_state.'+s for s in MEM}
    request, reply = BR+'request_level', BR+'reply_level'
    req1, rep1 = BR+'request_sync[1]', BR+'reply_sync[1]'
    roles = [*mem.values(),*host.values(),req1,rep1,request]
    pairs = {n+'~DUPLICATE':n for n in roles if n+'~DUPLICATE' in net.where}
    expected = {mem[s] for s in ('ISSUE','WRITE_DRAIN')} | {host[s] for s in ('IDLE','DRAIN','WAIT_REPLY')}
    need(set(pairs.values()) == expected | {req1,rep1,request}, "changed handshake register replicas")
    count = 0

    def equal(name, a, other):
        nonlocal count
        need(a == other, "wave transition mismatch at " + name)
        count += 1

    def clk(n):
        return SD if n.startswith(BR+'sd_state.') or n.startswith(BR+'request_sync') or n==reply else HOLLY

    @cache
    def step(n):
        pins = net.clocked(n,clk(n))
        return mux(net.signal(pins['ena']),both(inv(net.signal(pins['sclr'])),net.signal(pins['d'])),var(n))

    def view(states, state):
        subst = {}
        for label,n in states.items():
            # Quartus uses an inverted IDLE bit. All the state FFs power up low.
            subst[n] = int((label==state) != (label==next(iter(states))))
        subst.update({copy:subst.get(n,var(n)) for copy,n in pairs.items()})
        @cache
        def apply(value):
            if value < 2:
                return value
            name,low,high = b.nodes[value]
            return mux(subst.get(name,var(name)),apply(high),apply(low))
        return apply

    shared = view({},None)
    for copy,n in pairs.items():
        equal(copy,shared(step(copy)),shared(step(n)))
    for prefix,source in (('request',request+'~DUPLICATE'),('reply',reply)):
        first,second = (BR+prefix+f'_sync[{i}]' for i in range(2))
        equal(first,step(first),var(source))
        for n in (second,second+'~DUPLICATE'):
            equal(n,step(n),var(first))

    sd_live = comb(PREFIX+'transport_sd~0')
    fab_live = inv(comb(PREFIX+'transport_fab'))
    fabric_release = var('dreamcast_guest|fabric_reset|sync_regs[1]')
    wave_release = var('dreamcast_guest|wave_reset|sync_regs[1]')
    equal('SD reset',sd_live,both(fabric_release,wave_release,var(PREFIX+'sd_rst[1]')))
    equal('fabric reset',fab_live,both(fabric_release,wave_release,var(PREFIX+'fab_rst[1]')))
    req,ack = var(req1),var(rep1)
    ready = var(PHY+'ready~DUPLICATE')
    write = var(BR+'active_write')
    wr_ack = var(PHY+'wr_ack')
    busy = comb(PHY+'busy~0')
    # Reconstruct the controller accept from its queue, the bulk quota and
    # the lookahead arbiter with an active bridge offer.
    quota_bits = [var(PREFIX+f'legacy_grants[{i}]'+('~DUPLICATE' if i in (0,2,5) else '')) for i in range(7)]
    bulk_turn = both(var(PREFIX+'bulk_writes|head_valid'),var(PREFIX+'bulk_writes|wlive2~DUPLICATE'),
                     inv(var(PREFIX+'legacy_blocked')),quota_bits[6],*(inv(x) for x in quota_bits[:6]))
    lock = var(LOOK+'lock_offer')
    grant = both(sd_live,ready,inv(var(PHY+'q1_v~DUPLICATE')),inv(var(PREFIX+'bulk_offer')),
                 inv(var(PREFIX+'bulk_active~DUPLICATE')),inv(bulk_turn),inv(both(lock,var(LOOK+'lock_spec'))),
                 either(lock,write,inv(var(LOOK+'credits[3]'))))
    read_capture = net.signal(net.clocked(BR+'reply_packet[0]',SD)['ena'])
    read_event = view(mem,'READ')(read_capture)
    # The lookahead queue steers returned reads. Each five-bit entry ends
    # with a speculative flag. Only the head legacy entry may complete here.
    flags = [var(LOOK+f'order_q~{5*i+4}') for i in range(8)]
    for i in range(3):
        flags = [mux(var(LOOK+f'order_rd[{i}]'),flags[j+1],flags[j]) for j in range(0,len(flags),2)]
    credits = either(*(var(LOOK+f'credits[{i}]'+('~DUPLICATE' if i==3 else '')) for i in range(4)))
    equal('ordered PHY read reply',read_event,both(sd_live,var(PHY+'rd_valid'),credits,inv(flags[0])))
    busy_bits = b.support(busy)
    need(all(re.fullmatch(r'(?:q[01]_v|(?:rd_pipe|rd_beat|wr_left|wr_tail)\[\d+\])(?:~DUPLICATE)?',
                          n.removeprefix(PHY)) and n.startswith(PHY) for n in busy_bits),
         "unknown PHY busy source")
    equal('physical write drain',busy,either(*(var(n) for n in busy_bits)))
    request_capture = net.signal(net.clocked(BR+'active_write',SD)['ena'])
    equal('routed PHY issue',view(mem,'ISSUE')(inv(comb(BR+'i4481~2xsyn'))),grant)

    def verify_state(states, state, apply, live, successors):
        for target,n in states.items():
            idle = target==next(iter(states))
            actual = apply(step(n))
            equal(state+' -> '+target,inv(actual) if idle else actual,mux(live,successors.get(target,0),int(idle)))

    take = both(req,ready)
    for state in MEM:
        apply = view(mem,state)
        expected = {
            'SD_IDLE':{'SD_IDLE':inv(take),'ISSUE':take},
            'ISSUE':{'ISSUE':inv(grant),'READ':both(grant,inv(write)),'WRITE_ACK':both(grant,write)},
            'READ':{'READ':inv(read_event),'ACK':read_event},
            'WRITE_ACK':{'WRITE_ACK':inv(wr_ack),'WRITE_DRAIN':wr_ack},
            'WRITE_DRAIN':{'WRITE_DRAIN':busy,'ACK':inv(busy)},
            'ACK':{'ACK':req,'SD_IDLE':inv(req)},
        }[state]
        verify_state(mem,state,apply,sd_live,expected)
        complete = {'READ':read_event,'WRITE_DRAIN':inv(busy)}.get(state,0)
        held = both(req,var(reply)) if state=='ACK' else var(reply)
        equal(state+' reply',apply(step(reply)),both(sd_live,either(held,complete)))
        equal(state+' reply payload capture',apply(read_capture),both(sd_live,read_event) if state=='READ' else 0)
        equal(state+' request capture',apply(request_capture),both(sd_live,take) if state=='SD_IDLE' else 0)
    offer,miss = var('started~1xsyn'),var('i3310')
    for state in HOST:
        apply = view(host,state)
        expected = {'IDLE':{'IDLE':inv(offer),'LOOKUP':offer},'LOOKUP':{'WAIT_REPLY':miss,'RETURN':inv(miss)},
                    'WAIT_REPLY':{'WAIT_REPLY':inv(ack),'RETURN':ack},
                    'RETURN':{'DRAIN':ack,'IDLE':inv(ack)},'DRAIN':{'DRAIN':ack,'IDLE':inv(ack)}}[state]
        verify_state(host,state,apply,fab_live,expected)
        held = {'LOOKUP':either(var(request),miss),'WAIT_REPLY':both(var(request),inv(ack))}.get(state,var(request))
        equal(state+' request',apply(step(request)),both(fab_live,held))

    groups = {}
    copies = set()
    for n in net.where:
        if not n.startswith(BR):
            continue
        match = re.fullmatch(r'(active_write|active_line|active_be|active_wdata|reply_packet)(?:\[(\d+)\])?',n[len(BR):])
        if not match:
            continue
        family,bit = match.groups()
        groups.setdefault(family,set()).add(bit)
        pins = net.clocked(n,SD)
        equal(n+' capture enable',net.signal(pins['ena']),read_capture if family=='reply_packet' else request_capture)
        if family=='active_line':
            equal(n+' line address',net.signal(pins['d']),var(BR+f'saved_word[{bit}]'))
        elif family=='active_wdata':
            equal(n+' write data',net.signal(pins['d']),var(BR+f'saved_data[{int(bit)%32}]'))
        elif family=='active_be':
            lane,byte = divmod(int(bit),4)
            select = [var(BR+f'saved_word[{i+2}]') for i in range(2)]
            mask = both(var(BR+f'saved_mask[{byte}]'),
                        *(x if lane&(1<<i) else inv(x) for i,x in enumerate(select)))
            equal(n+' byte enable',net.signal(pins['d']),mask)
        elif family=='active_write':
            net.replicas({BR+'saved_write'},HOLLY)
            equal(n+' operation',net.signal(pins['d']),var(BR+'saved_write~DUPLICATE'))
        if family=='reply_packet':
            expected = PHY+f'rd_data[{bit}]'
            inverse,_,source = net.resolve(pins['d'])
            need(not inverse and source in ((expected,'q'),(expected+'~DUPLICATE','q')), "wrong returned SDRAM bit")
            if source[0]!=expected:
                copies.add(expected)
    net.replicas(copies,SD)
    need(groups['reply_packet']=={str(i) for i in range(128)}, "incomplete fitted SDRAM reply")
    reset_copies = {PREFIX+s for s in ('reset_pending','group|sealed','loader_owner','look|outstanding[1]')}
    net.replicas(reset_copies,HOLLY)
    first, release = (PREFIX+'bulk_writes|wlive'+str(i) for i in (1,2))
    net.replicas({release},SD)
    for n in (release,release+'~DUPLICATE'):
        pins = net.clocked(n,SD)
        equal(n+' live data',net.signal(pins['d']),var(first))
        equal(n+' live enable',net.signal(pins['ena']),1)
        equal(n+' live reset',net.signal(pins['sclr']),inv(sd_live))
    need(groups['active_line']=={str(i) for i in range(4,21)} and
         groups['active_be']=={str(i) for i in range(16)} and groups['active_write']=={None} and
         len(groups['active_wdata'])==32 and {int(i)%32 for i in groups['active_wdata']}==set(range(32)), "incomplete fitted SDRAM offer")
    return {'state_checks':count,'state_and_level_replicas':sorted(pairs),'read_data_replicas':sorted(copies),
            'pending_reset_replicas':sorted(reset_copies),'bulk_live_release':release+'~DUPLICATE',
            'payload_bits':{g:len(v) for g,v in groups.items()}}
