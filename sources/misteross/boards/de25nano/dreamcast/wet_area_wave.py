"""One-edge refinement of the two wave-service state machines on reviewed wet fits."""
from functools import cache
from itertools import product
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


def inspect(net, *, city=False, road=False, opb=False, disc=False):
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    def output(n):
        return net.cell(n)[2]['combout']
    def comb(n):
        return net.signal(output(n))
    # These are data/valid decisions made before the handshake. Explore both
    # values on every eligible cycle, including local hits with no SDRAM beat.
    need(sum((city,road,opb,disc))<=1, "ambiguous City handshake layout")
    offer_lut = 'started~0' if opb else 'started~0xsyn' if road else 'started~1xsyn'
    for name in (('i3310',) if city or disc else (offer_lut,'i3310')):
        net.cutpoints[output(BR+name)] = name
    net.signal.cache_clear()
    host = {} if city or opb or disc else {s:BR+'host_state.'+s for s in HOST}
    mem = {s:BR+'sd_state.'+s for s in MEM}
    request, reply = BR+'request_level', BR+'reply_level'
    req1, rep1 = BR+'request_sync[1]', BR+'reply_sync[1]'
    roles = [*mem.values(),*host.values(),req1,rep1,request]
    pairs = {n+'~DUPLICATE':n for n in roles if n+'~DUPLICATE' in net.where}
    if disc:
        expected = {mem['SD_IDLE'],mem['WRITE_ACK'],rep1}
    elif opb:
        expected = {mem[s] for s in ('ISSUE','READ','WRITE_DRAIN')} | {request}
    elif road:
        expected = ({mem[s] for s in ('SD_IDLE','WRITE_ACK','WRITE_DRAIN','ACK')} |
                    {host[s] for s in ('IDLE','DRAIN','WAIT_REPLY')} | {rep1,request})
        actual = {n for n in net.where if n.startswith(BR+'host_state.') and net.cell(n)[0]=='tennm_ff'}
        need(actual == set(host.values()) | {copy for copy,n in pairs.items() if n in host.values()} and
             all(net.cell(n)[1]['power_up']=='"low"' for n in actual), 'wrong road host state or initial value')
    elif city:
        expected = {mem[s] for s in ('SD_IDLE','ISSUE','READ','WRITE_DRAIN','ACK')} | {rep1,request}
    else:
        expected = ({mem[s] for s in ('ISSUE','WRITE_DRAIN')} |
                    {host[s] for s in ('IDLE','DRAIN','WAIT_REPLY')} | {req1,rep1,request})
    need(set(pairs.values()) == expected, "changed handshake register replicas")
    if road:
        # ISSUE uses both copies. Only collapse them after proving identical
        # physical FF controls and inputs in the SDRAM domain.
        net.replicas({BR+'active_write',BR+'active_wdata[127]'},SD)
    sd_copies = set()
    if disc:
        sd_copies = {PREFIX+n for n in ('bulk_offer','bulk_seen_ack','bulk_writes|head_valid','legacy_grants[5]',
                                        'look|credits[2]','look|credits[3]','look|order_rd[1]','look|order_rd[2]')} | {
            PHY+'q1_v',PHY+'wr_left[1]'}
        net.replicas(sd_copies, SD)
    if opb:
        sd_copies = {LOOK+'order_rd[0]', LOOK+'order_rd[1]', LOOK+'credits[1]',
                     PREFIX+'bulk_offer', PREFIX+'bulk_active', LOOK+'lock_offer', LOOK+'lock_spec',
                     *(PREFIX+f'legacy_grants[{i}]' for i in (0,4,5))}
        net.replicas(sd_copies, SD)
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
        subst.update({n+'~DUPLICATE':var(n) for n in sd_copies})
        if road:
            subst[BR+'active_write~DUPLICATE'] = var(BR+'active_write')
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
    for prefix,source in (('request',request if disc else request+'~DUPLICATE'),('reply',reply)):
        first,second = (BR+prefix+f'_sync[{i}]' for i in range(2))
        equal(first,step(first),var(source))
        for n in ((second,second+'~DUPLICATE') if second in expected else (second,)):
            equal(n,step(n),var(first))

    sd_live = comb(PREFIX+'transport_sd~0')
    fab_live = inv(comb(PREFIX+'transport_fab'))
    fabric_release = var('dreamcast_guest|fabric_reset|sync_regs[1]')
    wave_release = var('dreamcast_guest|wave_reset|sync_regs[1]')
    equal('SD reset',sd_live,both(fabric_release,wave_release,var(PREFIX+'sd_rst[1]')))
    equal('fabric reset',fab_live,both(fabric_release,wave_release,var(PREFIX+'fab_rst[1]')))
    req,ack = var(req1),var(rep1)
    if road:
        net.replicas({LOOK+'order_rd[1]',LOOK+'order_rd[2]',LOOK+'credits[2]',PREFIX+'bulk_active',
                      PHY+'q1_v', PREFIX+'legacy_grants[0]',PREFIX+'legacy_grants[5]'},SD)
    if city:
        net.replicas({LOOK+'order_rd[0]',LOOK+'credits[3]',PREFIX+'bulk_writes|head_valid',
                      *(PREFIX+f'legacy_grants[{i}]' for i in (0,2,5))},SD)
    if city or road or opb or disc:
        mem_regs = {n for n in net.where if n.startswith(BR+'sd_state.') and net.cell(n)[0]=='tennm_ff'}
        need(mem_regs == set(mem.values()) | {copy for copy,n in pairs.items() if n in mem.values()},
             "unexpected SDRAM state registers")

    def routed(name, *, use_copy):
        return var(name+'~DUPLICATE' if use_copy else name)
    ready = routed(PHY+'ready',use_copy=not (city or road or opb or disc))
    write = var(BR+'active_write')
    wr_ack = var(PHY+'wr_ack')
    busy = comb(PHY+'busy~0')
    # Reconstruct the controller accept from its queue, the bulk quota and
    # the lookahead arbiter with an active bridge offer.
    quota_bits = [var(PREFIX+f'legacy_grants[{i}]'+('~DUPLICATE' if i in (0,2,5) else '')) for i in range(7)]
    if opb:
        quota_bits = [var(PREFIX+f'legacy_grants[{i}]') for i in range(7)]
        completion_toggle(net, equal, busy, sd_live, fab_live, opb=True)
    if road:
        quota_bits[2] = comb(PREFIX+'legacy_grants[2]~1')
        quota_bits[5] = var(PREFIX+'legacy_grants[5]')
        quota_bits[6] = comb(PREFIX+'legacy_grants[6]~2')
    if disc:
        quota_bits = disc_quota(net, equal, shared)
        completion_toggle(net, equal, busy, sd_live, fab_live, disc=True)
        busy = shared(busy)
    bulk_turn = both(routed(PREFIX+'bulk_writes|head_valid',use_copy=city),routed(PREFIX+'bulk_writes|wlive2',use_copy=not (city or opb or disc)),
                     inv(var(PREFIX+'legacy_blocked')),quota_bits[6],*(inv(x) for x in quota_bits[:6]))
    lock = var(LOOK+'lock_offer')
    grant = both(sd_live,ready,inv(routed(PHY+'q1_v',use_copy=not (city or opb))),inv(var(PREFIX+'bulk_offer')),
                 inv(routed(PREFIX+'bulk_active',use_copy=not (city or opb or disc))),inv(bulk_turn),inv(both(lock,var(LOOK+'lock_spec'))),
                 either(lock,write,inv(routed(LOOK+'credits[3]',use_copy=city))))
    if disc:
        grant = shared(grant)
    read_capture = net.signal(net.clocked(BR+'reply_packet[0]',SD)['ena'])
    read_event = view(mem,'READ')(read_capture)
    # The lookahead queue steers returned reads. Each five-bit entry ends
    # with a speculative flag. Only the head legacy entry may complete here.
    flags = [var(LOOK+f'order_q~{5*i+4}') for i in range(8)]
    if road:
        flags[2] = comb(LOOK+'order_q~14RTMUX')
        road_retiming(net, equal, quota_bits, flags[2], busy, sd_live, fab_live)
    for i in range(3):
        selector = routed(LOOK+f'order_rd[{i}]',use_copy=(i>0 if road else city and i==0))
        flags = [mux(selector,flags[j+1],flags[j]) for j in range(0,len(flags),2)]
    credits = either(*(routed(LOOK+f'credits[{i}]',use_copy=not opb and i==(2 if road else 3)) for i in range(4)))
    if disc:
        flags[0],credits = shared(flags[0]),shared(credits)
    equal('ordered PHY read reply',read_event,both(sd_live,var(PHY+'rd_valid'),credits,inv(flags[0])))
    busy_bits = b.support(busy)
    need(all(re.fullmatch(r'(?:q[01]_v|(?:rd_pipe|rd_beat|wr_left|wr_tail)\[\d+\])(?:~DUPLICATE)?',
                          n.removeprefix(PHY)) and n.startswith(PHY) for n in busy_bits),
         "unknown PHY busy source")
    equal('physical write drain',busy,either(*(var(n) for n in busy_bits)))
    request_capture = net.signal(net.clocked(BR+'active_write',SD)['ena'])
    issue = BR+('i4481~3xsyn' if road or disc else 'i4481~2' if city else 'i4481~2xsyn')
    equal('routed PHY issue',view(mem,'ISSUE')(inv(comb(issue))),grant)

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
    offer,miss = var(offer_lut),var('i3310')
    if opb:
        opb_host(net, equal, step, fab_live, miss, ack, offer)
    for state in host:
        apply = view(host,state)
        expected = {'IDLE':{'IDLE':inv(offer),'LOOKUP':offer},'LOOKUP':{'WAIT_REPLY':miss,'RETURN':inv(miss)},
                    'WAIT_REPLY':{'WAIT_REPLY':inv(ack),'RETURN':ack},
                    'RETURN':{'DRAIN':ack,'IDLE':inv(ack)},'DRAIN':{'DRAIN':ack,'IDLE':inv(ack)}}[state]
        verify_state(host,state,apply,fab_live,expected)
        held = {'LOOKUP':either(var(request),miss),'WAIT_REPLY':both(var(request),inv(ack))}.get(state,var(request))
        equal(state+' request',apply(step(request)),both(fab_live,held))

    groups = {}
    copies = set()
    if road:
        net.replicas({BR+f'saved_word[{i}]' for i in (2,3,10,11,12)},HOLLY)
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
            equal(n+' line address',net.signal(pins['d']),routed(BR+f'saved_word[{bit}]',
                  use_copy=int(bit) in (10,11,20) if disc else int(bit) in (13,15,16,20) if opb else
                  road and int(bit) in (10,11,12)))
        elif family=='active_wdata':
            equal(n+' write data',net.signal(pins['d']),var(BR+f'saved_data[{int(bit)%32}]'))
        elif family=='active_be':
            lane,byte = divmod(int(bit),4)
            select = [routed(BR+f'saved_word[{i+2}]',use_copy=(opb or disc) and i==0) for i in range(2)]
            mask = both(var(BR+f'saved_mask[{byte}]'),
                        *(x if lane&(1<<i) else inv(x) for i,x in enumerate(select)))
            equal(n+' byte enable',net.signal(pins['d']),mask)
        elif family=='active_write':
            if not (road or opb or disc):
                net.replicas({BR+'saved_write'},HOLLY)
            equal(n+' operation',net.signal(pins['d']),routed(BR+'saved_write',use_copy=not (road or disc)))
        if family=='reply_packet':
            expected = PHY+f'rd_data[{bit}]'
            inverse,_,source = net.resolve(pins['d'])
            need(not inverse and source in ((expected,'q'),(expected+'~DUPLICATE','q')), "wrong returned SDRAM bit")
            if source[0]!=expected:
                copies.add(expected)
    net.replicas(copies,SD)
    need(groups['reply_packet']=={str(i) for i in range(128)}, "incomplete fitted SDRAM reply")
    reset_copies = {PREFIX+s for s in ('reset_pending','group|sealed','loader_owner','look|outstanding[1]')}
    if opb:
        reset_copies = {PREFIX+'reset_pending', PREFIX+'group|sealed'}
    if city or road:
        reset_copies.remove(LOOK+'outstanding[1]')
    if disc:
        from boards.de25nano.dreamcast.wet_reset import DISC_INPUT_COPIES
        reset_copies = DISC_INPUT_COPIES
    net.replicas(reset_copies,HOLLY)
    first, release = (PREFIX+'bulk_writes|wlive'+str(i) for i in (1,2))
    if city or road or opb or disc:
        pins = net.clocked(first,SD)
        equal(first+' live data',net.signal(pins['d']),both(fab_live,sd_live))
        equal(first+' live enable',net.signal(pins['ena']),1)
        equal(first+' live reset',net.signal(pins['sclr']),0)
    if not (city or opb or disc):
        net.replicas({release},SD)
    for n in ((release,) if city or opb or disc else (release,release+'~DUPLICATE')):
        pins = net.clocked(n,SD)
        equal(n+' live data',net.signal(pins['d']),var(first))
        equal(n+' live enable',net.signal(pins['ena']),1)
        equal(n+' live reset',net.signal(pins['sclr']),inv(sd_live))
    need(groups['active_line']=={str(i) for i in range(4,21)} and
         groups['active_be']=={str(i) for i in range(16)} and groups['active_write']=={None} and
         len(groups['active_wdata'])==32 and {int(i)%32 for i in groups['active_wdata']}==set(range(32)), "incomplete fitted SDRAM offer")
    return {'state_checks':count,'state_and_level_replicas':sorted(pairs),'read_data_replicas':sorted(copies),
            'pending_reset_replicas':sorted(reset_copies),'bulk_live_release':release if city or opb or disc else release+'~DUPLICATE',
            **({'pending':inspect_city_pending(net),'retimed_host':inspect_retimed_host(net)} if city else {}),
            **({'pending':inspect_city_pending(net,opb=True),'request_source':request+'~DUPLICATE',
                'bulk_completion_source':PREFIX+'bulk_completion'} if opb else {}),
            **({'pending':inspect_city_pending(net,road=True),'request_source':request+'~DUPLICATE',
                'bulk_completion_source':PREFIX+'bulk_completion'} if road else {}),
            **({'pending':inspect_city_pending(net,disc=True),'retimed_host':inspect_retimed_host(net,disc=True),
                'request_source':request,'bulk_completion_source':PREFIX+'bulk_completion'} if disc else {}),
            'payload_bits':{g:len(v) for g,v in groups.items()}}


def opb_host(net, equal, step, live, miss, ack, offer):
    """Prove the decoder, then check every physical encoding of each host state."""
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    states = {s:BR+'host_state.'+s for s in HOST if s!='DRAIN'}
    taps = [BR+'host_state.DRAIN~LRTM'+suffix for suffix in ('','_1','_2','_3','_4')]
    roots = set(states.values())
    names = {n for n in net.where if n.startswith(BR+'host_state.') and net.cell(n)[0]=='tennm_ff'}
    need(names==roots | {n+'~DUPLICATE' for n in roots} | set(taps) and
         all(net.cell(n)[1]['power_up']=='"low"' for n in names), 'different OPB host state registers')
    net.replicas(roots,HOLLY)
    def decode(returned, reply, drain, valid, advancing):
        return both(either(returned,drain),reply,valid,inv(advancing))
    idle = states['IDLE']
    request = BR+'request_level'
    capture = net.signal(net.clocked(BR+'saved_write',HOLLY)['ena'])
    saved = {BR+'saved_write', BR+'saved_no_fill'} | {
        BR+f'saved_{field}[{i}]' for field,lo,hi in (('data',0,32),('word',2,21),('mask',0,4))
        for i in range(lo,hi)}
    copies = {BR+'saved_write'} | {BR+f'saved_word[{i}]' for i in (2,13,15,16,18,19,20)}
    net.replicas(copies,HOLLY)
    payload = {n for n in net.where if n.startswith(BR+'saved_') and net.cell(n)[0]=='tennm_ff'}
    need(payload == saved | {n+'~DUPLICATE' for n in copies}, 'changed OPB request payload')
    for n in payload:
        ff = net.clocked(n,HOLLY)
        need(net.signal(ff['ena'])==capture and net.signal(ff['sclr'])==0, 'saved request not held '+n)
    equal('drain feedback',step(taps[2]),decode(*map(var,taps)))
    following = decode(*map(step,taps))
    for state in HOST:
        # The four ordinary state bits plus this decoder form a one-hot
        # encoding with active-low IDLE. Check this invariant inductively.
        expected = {'IDLE':{'IDLE':inv(offer),'LOOKUP':offer},'LOOKUP':{'WAIT_REPLY':miss,'RETURN':inv(miss)},
                    'WAIT_REPLY':{'WAIT_REPLY':inv(ack),'RETURN':ack},
                    'RETURN':{'DRAIN':ack,'IDLE':inv(ack)},'DRAIN':{'DRAIN':ack,'IDLE':inv(ack)}}[state]
        held = {'LOOKUP':either(var(request),miss),'WAIT_REPLY':both(var(request),inv(ack))}.get(state,var(request))
        for values in product((0,1),repeat=len(taps)):
            if decode(*values)!=int(state=='DRAIN'):
                continue
            subst = {n:int((n==idle) != (s==state)) for s,n in states.items()}
            subst.update({n+'~DUPLICATE':v for n,v in list(subst.items())})
            subst.update(zip(taps,values))
            @cache
            def apply(value):
                if value<2:
                    return value
                n,lo,hi = b.nodes[value]
                return mux(subst.get(n,var(n)),apply(hi),apply(lo))
            for s in HOST:
                actual = apply(following if s=='DRAIN' else step(states[s]))
                equal(state+' -> '+s,inv(actual) if s=='IDLE' else actual,mux(live,expected.get(s,0),int(s=='IDLE')))
            equal(state+' request',apply(step(request)),both(live,held))
            equal(state+' payload',apply(capture),both(live,offer) if state=='IDLE' else 0)


def road_retiming(net, equal, quota, flag, busy, sd_live, fab_live):
    """Reconstruct the two retimed quota bits and the third queue entry's flag."""
    b = net.b
    var, inv, both, mux = b.var, b.invert, b.both, b.select

    def stage(name, source, port='q'):
        pins = net.clocked(name,SD)
        need(net.resolve(pins['d']) == net.resolve(net.cell(source)[2][port]) and
             net.signal(pins['ena'])==1 and net.signal(pins['sclr'])==0,
             'changed road retiming input '+name)
        return var(name)

    # Each LRTM group samples the old bit, carry inputs and operation on
    # one SDRAM edge. Check the decoded result for every input combination.
    base = PREFIX+'legacy_grants'
    two, six = base+'[2]~LRTM', base+'[6]~LRTM'
    clear = stage(six+'_18',PREFIX+'i664','combout')
    update = stage(six+'_19',PREFIX+'i703~2','combout')
    old2 = stage(two,base+'[2]~1','combout')
    old6 = stage(six,base+'[6]~2','combout')
    carry2 = both(stage(two+'_20',base+'[0]~DUPLICATE'),stage(two+'_21',base+'[1]'))
    carry6 = both(stage(six+'_16',base+'[5]~DUPLICATE'),inv(stage(six+'_17',PREFIX+'add_0~1','combout')))
    for bit,old,carry in ((2,old2,carry2),(6,old6,carry6)):
        equal('retimed quota '+str(bit),quota[bit],mux(update,both(inv(clear),mux(carry,inv(old),old)),old))
    for index,name in ((3,'add_0~0'),(5,'add_0~1')):
        equal('quota carry '+str(index),net.signal(net.cell(PREFIX+name)[2]['combout']),inv(both(*quota[:index])))

    net.replicas({LOOK+'order_wr[0]'},SD)
    ptr = [stage(LOOK+'order_q~12LRTM_'+str(i+111),LOOK+f'order_wr[{i}]'+('~DUPLICATE' if i==0 else ''))
           for i in range(3)]
    new = inv(stage(LOOK+'order_q~12LRTM_114',LOOK+'new_read~0','combout'))
    spec = stage(LOOK+'order_q~14LRTM_107',LOOK+'choose_spec~0','combout')
    old = stage(LOOK+'order_q~14LRTM',LOOK+'order_q~14RTMUX','combout')
    equal('ordered read at slot 2',flag,mux(both(new,inv(ptr[0]),ptr[1],inv(ptr[2])),spec,old))

    completion_toggle(net, equal, busy, sd_live, fab_live)


def disc_quota(net, equal, shared):
    """Prove the five retimed and two ordinary bits of the bulk quota counter."""
    b = net.b
    var, inv, both, mux = b.var, b.invert, b.both, b.select
    base = PREFIX+'legacy_grants'
    names = [base+f'[{i}]~{suffix}' for i,suffix in enumerate((3,5,1,6,0))]
    def output(n):
        return net.cell(n)[2]['combout']
    def stage(suffix, source):
        n = base+suffix
        pins = net.clocked(n,SD)
        need(net.resolve(pins['d'])==net.resolve(output(source)) and
             net.signal(pins['ena'])==1 and net.signal(pins['sclr'])==0,
             'wrong quota retiming input '+n)
        return var(n)

    # Every old bit, carry, clear and update term in a decoded result
    # must refer to the same SDRAM edge. No assumption about traffic.
    quota = [net.signal(output(n)) for n in names]+[var(base+f'[{i}]') for i in (5,6)]
    clear = stage('[1]~LRTM_9', PREFIX+'i664')
    update = stage('[1]~LRTM_10', PREFIX+'i703~2')
    old = [stage(f'[{i}]~LRTM'+('_8' if i==1 else ''),n) for i,n in enumerate(names)]
    bit0 = stage('[1]~LRTM', names[0])
    carries = (1,bit0,both(bit0,old[1]),inv(stage('[3]~LRTM_11', PREFIX+'add_0~0')),
               both(stage('[4]~LRTM_12',names[3]),inv(stage('[4]~LRTM_13',PREFIX+'add_0~0'))))
    for i,carry in enumerate(carries):
        equal('decoded quota '+str(i),quota[i],mux(update,both(inv(clear),mux(carry,inv(old[i]),old[i])),old[i]))
    for i in (3,5):
        equal('quota carry '+str(i),net.signal(output(PREFIX+'add_0~'+str(int(i==5)))),inv(both(*quota[:i])))
    clear = net.signal(output(PREFIX+'i664'))
    update = net.signal(output(PREFIX+'i703~2'))
    for i in (5,6):
        pins = net.clocked(base+f'[{i}]',SD)
        need(net.signal(pins['ena'])==1 and net.signal(pins['sclr'])==0,'wrong direct quota controls')
        value = mux(both(*quota[:i]),inv(quota[i]),quota[i])
        equal('direct quota '+str(i),shared(net.signal(pins['d'])),shared(mux(update,both(inv(clear),value),quota[i])))
    return quota


def completion_toggle(net, equal, busy, sd_live, fab_live, *, opb=False, disc=False):
    var, inv, both, mux = net.b.var, net.b.invert, net.b.both, net.b.select
    # The duplicate feeds the completion toggle. The original, with the
    # very same D, clocks the first of the three Holly sampling stages.
    source = PREFIX+'bulk_completion'
    if disc:
        need(source+'~DUPLICATE' not in net.where,'unexpected completion replica')
    else:
        net.replicas({source},SD)
    pins = net.clocked(source,SD)
    seen = PREFIX+'bulk_seen_ack'
    if opb or disc:
        net.replicas({seen},SD)
        seen += '~DUPLICATE'
    complete = both(var(PREFIX+'bulk_active'),var(seen),inv(busy))
    previous = var(source if disc else source+'~DUPLICATE')
    equal('bulk completion toggle',net.signal(pins['d']),mux(complete,inv(previous),previous))
    equal('bulk completion enable',net.signal(pins['ena']),1)
    equal('bulk completion reset',net.signal(pins['sclr']),inv(sd_live))
    previous = source
    for i in range(3):
        name = source+f'_sync[{i}]'
        pins = net.clocked(name,HOLLY)
        equal(name+' source',net.signal(pins['d']),var(previous))
        equal(name+' enable',net.signal(pins['ena']),1)
        equal(name+' clear',net.signal(pins['sclr']),inv(fab_live))
        previous = name


def inspect_retimed_host(net, *, disc=False):
    """Refine the fitted state machine from power-up, including synchronous reset.

    No assumptions on when replies arrive, or on prior loader or cache decisions.
    The two physical reply sinks have already been checked for identical sampling.
    """
    b = net.b
    regs = sorted(n for n in net.where if n.startswith(BR+'host_state.') and net.cell(n)[0]=='tennm_ff')
    if disc:
        regs.extend(PREFIX+'storeq|'+n for n in ('direct_word[19]~RTM_3','owner.DIRECT~RTM_4'))
    need(len(regs)==(12 if disc else 13) and all(net.cell(n)[1]['power_up']=='"low"' for n in regs),
         "changed retimed wave host state or initial values")
    request = BR+'request_level'
    reply = BR+'reply_sync[1]'
    init = BR+'initialized_sync[1]'
    net.replicas({reply} if disc else {request,reply,init},HOLLY)
    blocked = 'storeq|bridge_valid~1xsyn_3' if disc else 'storeq|bridge_valid~2xsyn'
    def output(n):
        return net.cell(n)[2]['combout']
    # Reset was proved against the domain release FFs before this cut.
    for n,role in ((PREFIX+'transport_fab','reset'),(PREFIX+blocked,'blocked'),
                   (PREFIX+'loader_offer~0','load'),(BR+'i3310','miss')):
        net.cutpoints[output(n)] = role
    net.signal.cache_clear()
    def step(n):
        pins = net.clocked(n,HOLLY)
        return b.select(net.signal(pins['ena']),b.both(b.invert(net.signal(pins['sclr'])),
                                                       net.signal(pins['d'])),b.var(n))
    capture = net.signal(output(BR+'saved_word[20]~0'))
    fields = {'saved_write','saved_no_fill'} | {f'saved_{key}[{i}]' for key,lo,hi in
               [('data',0,32),('word',2,21),('mask',0,4)] for i in range(lo,hi)}
    word_bits = (2,10,11,14,16,20) if disc else (12,13,14)
    copies = {BR+'saved_write'} | {BR+f'saved_word[{i}]' for i in word_bits}
    payload = {n for n in net.where if n.startswith(BR+'saved_') and net.cell(n)[0]=='tennm_ff'}
    need(payload == {BR+f for f in fields} | {n+'~DUPLICATE' for n in copies}, "changed saved request payload")
    net.replicas(copies,HOLLY)
    for n in payload:
        pins = net.clocked(n,HOLLY)
        need(net.signal(pins['ena'])==capture and net.signal(pins['sclr'])==0, "saved request not held "+n)
    def state_bit(i):
        return net.signal(output(BR+'host_state~'+str(i)))
    decode = [b.invert(state_bit(9)),state_bit(11) if disc else b.var(BR+'host_state.LOOKUP'),state_bit(10),state_bit(8),state_bit(12)]
    # The disc fit also retimes the loader and nonempty-store flags into
    # the host. Their decoders feed the powered-reset acknowledgement.
    resets, owners = [], []
    if disc:
        store = PREFIX+'storeq|owner.'
        stores = {n for n in net.where if n.startswith(store) and n not in regs and net.cell(n)[0]=='tennm_ff'}
        resets = [PREFIX+n for n in ('loader_owner~RTM','loader_owner~RTM_1','loader_owner~RTM_2',
                                     'storeq|favour_drain~RTM_1','storeq|favour_drain~RTM_3')]
        need(stores=={store+n+'~RTM' for n in ('DRAIN','NONE')} |
                     {store+'DIRECT~RTM'+s for s in ('','_1','_2','_3','_3DUPLICATE')} and
             all(net.cell(n)[1]['power_up']=='"low"' for n in stores) and
             all(net.cell(n)[1]['power_up']=='"dont_care"' for n in resets+[request]),
             'wrong initial host ownership')
        regs += sorted(stores)+resets
        net.cutpoints[output(PREFIX+'storeq|choose_drain~xsyn')] = 'choose'
        net.signal.cache_clear()
        owners = [net.signal(output(PREFIX+n)) for n in ('i199~0','storeq|owner~4')]
    transitions = [step(n) for n in regs+[request]]+[capture]

    def evaluate(case, values):
        result = []
        for t in values:
            while t>1:
                name,low,high = b.nodes[t]
                need(name in case, "unexpected wave feedback "+name)
                t = high if case[name] else low
            result.append(t)
        return tuple(result)

    # Force convergence on reset for every uninitialized request and
    # owner encoding. On all subsequent cycles reset is unconstrained.
    work = {((0,)*len(regs),0,0,0,0)}
    seen = set()
    edges = 0
    while work:
        held,req,state,loading,storing = work.pop()
        seen.add((held,req,state,loading,storing))
        case = dict(zip(regs,held,strict=True))
        case[request] = req
        need(evaluate(case,decode)==tuple(int(i==state) for i in range(len(HOST))),
             "wave host state decode differs from "+HOST[state])
        if disc:
            need(evaluate(case,owners)==(loading,storing), 'wrong retimed owner decode')
        for reset,hit,ack,initialized,load,blocked,choice in product(*([(0,1)]*6), (0,1) if disc else (0,)):
            case.update({'reset':reset,'blocked':blocked,'load':load,'miss':1-hit,reply:ack,
                         reply+'~DUPLICATE':ack,init:initialized,'choose':choice})
            start = int(not reset and not state and not ack and initialized and (load or not blocked))
            new = evaluate(case,transitions)
            if reset and not any(held) and not req:
                for bits in product((0,1),repeat=1+len(resets)):
                    other = {**case, **dict(zip(resets,bits[1:],strict=True)),request:bits[0]}
                    need(new==evaluate(other,transitions), 'uninitialized request or ownership survives reset')
            need(new[-1]==start, "wrong saved request strobe")
            # HOST order is IDLE, LOOKUP, WAIT_REPLY, RETURN, DRAIN.
            next_state = 0 if reset else (start,3 if hit else 2,3 if ack else 2,
                                          4 if ack else 0,4 if ack else 0)[state]
            level = 0 if reset else 1 if state==1 and not hit else 0 if state==2 and ack else req
            need(new[-2]==level, "wave request changed at "+HOST[state])
            owner_load = owner_store = 0
            if disc and not reset:
                owner_load = 0 if state==3 else load if start else loading
                owner_store = 0 if state==3 and not loading else 1 if start and not load else storing
            successor = (new[:-2],level,next_state,owner_load,owner_store)
            if successor not in seen:
                work.add(successor)
            edges += 1
    need((len(seen),edges)==((361,46208) if disc else (42,2688)) and
         {s for _,_,s,_,_ in seen}==set(range(len(HOST))), "incomplete wave host transition coverage")
    return {'request_source':request if disc else request+'~DUPLICATE','saved_payload_registers':len(payload),
            'state_registers':regs,'reachable_states':len(seen),'transitions':edges}


def inspect_city_pending(net, *, road=False, opb=False, disc=False):
    """Prove that audio stays muted until the wave queues have drained."""
    from boards.de25nano.dreamcast import wet_reset as r
    b = net.b
    var, inv, both, either = b.var, b.invert, b.both, b.either
    need(sum((road,opb,disc))<=1, 'ambiguous pending layout')
    if disc:
        copies, controller, data_roots = r.DISC_INPUT_COPIES, r.DISC_CONTROLLER_COPY, r.DISC_DATA_ROOTS
    elif opb:
        copies, controller, data_roots = r.OPB_INPUT_COPIES, r.G+'controller_sync[1]', r.OPB_DATA_ROOTS
    else:
        copies = r.ROAD_INPUT_COPIES if road else r.CITY_INPUT_COPIES
        controller = r.ROAD_CONTROLLER_COPY if road else r.CITY_CONTROLLER_COPY
        data_roots = r.ROAD_DATA_ROOTS if road else r.CITY_DATA_ROOTS
    if disc:
        need(r.PD not in net.where, 'unexpected reset-pending replica')
    else:
        copies = copies | {r.P}
    net.replicas(copies,HOLLY)
    # The controller check proves the routing FF samples the original
    # first synchronizer stage. The parent joins this exact name.
    aliases = {n+'~DUPLICATE':n for n in copies}
    if not opb:
        aliases[controller] = r.G+'controller_sync[1]'

    @cache
    def logical(t):
        if t<2:
            return t
        name, low, high = b.nodes[t]
        return b.select(var(aliases.get(name,name)),logical(high),logical(low))

    def lut(name):
        return net.signal(net.cell(name)[2]['combout'])

    common = inv(both(*(var(r.G+name) for name in ('calibration_sync[1]','controller_sync[1]',
                                                   'console|boot_loader|running','fabric_reset|sync_regs[1]'))))
    source = lut(r.G+'console|i433~0')
    need((logical(source) if road or disc else source)==common, 'wrong audio-reset source')
    # The fitted mute and ack LUTs are active low. The one-hot NONE
    # state is inverted. The IDLE decoder is verified on every reachable
    # host state by inspect_retimed_host.
    muted = either(common,var(r.P))
    need(logical(lut(PREFIX+'audio_muted~0'))==inv(muted), 'wrong audio mute equation')
    if road or opb:
        # The IDLE and NONE bits in this one-hot encoding are active low.
        not_idle = var(BR+'host_state.IDLE')
    else:
        not_idle = lut(BR+'host_state~9')
        need(b.support(not_idle)==(r.DISC_BRIDGE_IDLE if disc else r.CITY_BRIDGE_IDLE), 'wrong drain state inputs')
    busy = either(not_idle,var(BR+'reply_sync[1]'),var(PREFIX+'group|active'),
                  lut(PREFIX+'i199~0') if disc else var(PREFIX+'loader_owner'),
                  lut(PREFIX+'storeq|owner~4') if disc else var(PREFIX+'storeq|owner.NONE'),
                  *(var(PREFIX+q+f'[{i}]') for q in ('look|outstanding','storeq|occupancy') for i in range(4)))
    ack = both(muted,inv(busy))
    need(logical(lut(PREFIX+'powered_reset_ack~0'))==inv(ack), 'wrong powered reset acknowledgement')
    pins = net.clocked(r.P,HOLLY)
    d = net.signal(pins['d'])
    need(b.support(d)==data_roots and net.signal(pins['ena'])==1 and
         net.signal(pins['sclr'])==lut(PREFIX+'transport_fab') and
         logical(d)==either(common,both(var(r.P),inv(ack))), 'wrong pending reset state transition')
    return {'data_sources':sorted(b.support(d)),'controller_receiver':controller,
            'bridge_idle_inputs':sorted(b.support(not_idle)),'replicas':sorted(aliases)}
