"""Registered logic cones in the Quartus 26.3 final simulation export."""
from functools import cache
import hashlib
import mmap
import re

from boards.de25nano.dreamcast.signoff import ControllerFunctionalProof


def need(ok, message):
    if not ok:
        raise ValueError("Dreamcast fitted logic: " + message)


class Decisions:
    """Reduced ordered Boolean diagrams. Node equality is functional equality."""

    def __init__(self):
        self.nodes = [None, None]
        self.unique = {}
        # Keep caches local to a single fitted export.
        self.select = cache(self.select)
        self.table = cache(self.table)
        self.support = cache(self.support)

    def node(self, name, low, high):
        if low == high:
            return low
        key = name, low, high
        if key not in self.unique:
            self.unique[key] = len(self.nodes)
            self.nodes.append(key)
        return self.unique[key]

    def var(self, name):
        return self.node(name, 0, 1)

    def select(self, cond, yes, no):
        if cond < 2:
            return yes if cond else no
        if yes == no or (yes, no) == (1, 0):
            return yes if yes == no else cond
        name = min(self.nodes[x][0] for x in (cond, yes, no) if x >= 2)

        def split(x):
            if x >= 2 and self.nodes[x][0] == name:
                return self.nodes[x][1:]
            return x, x

        low, high = zip(*map(split, (cond, yes, no)))
        return self.node(name, self.select(*low), self.select(*high))

    def invert(self, a):
        return self.select(a, 0, 1)

    def both(self, *terms):
        value = 1
        for term in terms:
            value = self.select(term, value, 0)
        return value

    def either(self, *terms):
        value = 0
        for term in terms:
            value = self.select(term, 1, value)
        return value

    def table(self, mask, pins):
        if not pins:
            return mask & 1
        half = 1 << (len(pins) - 1)
        return self.select(pins[-1], self.table(mask >> half, pins[:-1]),
                           self.table(mask & ((1 << half) - 1), pins[:-1]))

    def support(self, value):
        if value < 2:
            return frozenset()
        name, low, high = self.nodes[value]
        return {name} | self.support(low) | self.support(high)


def normalized(raw):
    return re.sub(rb'[\s\\]+', b'', raw).decode('ascii')


class Netlist:
    """Index literal primitive outputs and follow a single, unambiguous driver."""

    TOKENS = re.compile(
        rb'^(?:(?P<prim>tennm_\w+)\s*#\(|(?P<name>\\[^\s]+)\s+\(\s*$|'
        rb'[ \t]*\.(?P<port>q|combout|sumout|cout|shareout|o)\((?P<net>[^\r\n()]*)\)[,)]|'
        rb'assign\s+(?P<left>[^=;\r\n]+)=\s*(?P<right>[^;\r\n]+);)', re.M)

    def __init__(self, path, model, primitives):
        self.models, order, ff = ControllerFunctionalProof._models(model, primitives)
        need(tuple(order) == tuple('data' + c for c in 'abcdef') and
             ff == {(d, clear): d & (1-clear) for d in (0, 1) for clear in (0, 1)},
             "unrecognized vendor LUT or FF table")
        self.file = path.open('rb')
        self.raw = mmap.mmap(self.file.fileno(), 0, access=mmap.ACCESS_READ)
        self.digest = hashlib.sha256(self.raw).hexdigest()
        self.where, self.drivers, self.aliases = {}, {}, {}
        self.duplicates = set()
        name, start = None, 0
        for match in self.TOKENS.finditer(self.raw):
            field = match.lastgroup
            if field == 'prim':
                start, name = match.start(), None
            elif field == 'name':
                name = normalized(match['name'])
                if name in self.where:
                    self.duplicates.add(name)
                self.where[name] = start
            elif field == 'right':
                key = normalized(match['left'])
                if key in self.aliases or key in self.drivers:
                    self.duplicates.add(key)
                self.aliases[key] = normalized(match['right'])
            elif field == 'net' and name is not None:
                key = normalized(match['net'])
                if key:
                    if key in self.drivers or key in self.aliases:
                        self.duplicates.add(key)
                    self.drivers[key] = name, match['port'].decode()
        self.cell = cache(self.cell)
        self.resolve = cache(self.resolve)
        self.signal = cache(self.signal)
        self.b = Decisions()
        self.cutpoints = {}
        with model.open('rb') as vendor:
            model_text = vendor.read()
        need(all(fragment in model_text for fragment in (
            b'upper_half_mask[{datae_in, datag_in, dataf_in, datab_in, dataa_in }]',
            b'lower_half_mask[{datae_in, datad_in, datac_in, datab_in, dataa_in }]')),
            'unrecognized extended LUT input order')

    def close(self):
        for f in (self.cell, self.resolve, self.signal):
            f.cache_clear()
        self.raw.close()
        self.file.close()

    def cell(self, name):
        need(name in self.where and name not in self.duplicates, "missing or ambiguous primitive " + name)
        start = self.where[name]
        inst = self.raw.find(('\\' + name + ' (').encode(), start)
        pins = self.raw.find(b'\n\t.', inst)
        end = self.raw.find(b'\n\n', pins)
        need(start <= inst < pins < end, "incomplete primitive " + name)
        body = re.sub(rb'//[^\n]*', b'', self.raw[start:end])
        return ControllerFunctionalProof._instance(b' '.join(body.split()).decode(), name)

    def resolve(self, net):
        walked, inverse = set(), False
        while True:
            need(net not in walked and net not in self.duplicates, "ambiguous or cyclic signal " + net)
            walked.add(net)
            if net.startswith('~'):
                inverse, net = not inverse, net[1:]
            elif net in self.aliases:
                net = self.aliases[net]
            else:
                return inverse, net, self.drivers.get(net)

    def signal(self, net):
        inverse, wire, driver = self.resolve(net)
        if wire in ("1'b0", "1'b1"):
            value = int(wire[-1])
        elif wire in self.cutpoints:
            value = self.b.var(self.cutpoints[wire])
        elif driver is None:
            raise ValueError("undriven fitted cone input " + wire)
        elif driver[1] == 'q':
            value = self.b.var(driver[0])
        else:
            name, port = driver
            kind, params, pins = self.cell(name)
            need(kind == 'tennm_lcell_comb' and port == 'combout' and params['shared_arith'] == '"off"' and
                 params['extended_lut'] in ('"off"','"on"') and re.fullmatch("64'h[0-9A-Fa-f]{16}", params['lut_mask']),
                 "unsupported fitted LUT " + name)
            mask = int(params['lut_mask'][4:], 16)
            def lut(bits, ports):
                return self.b.table(bits,tuple(self.signal(pins['data'+c]) for c in ports))
            if params['extended_lut'] == '"on"':
                value = self.b.select(self.signal(pins['datah']),lut(mask >> 32,'abfge'),
                                      lut(mask & 0xffffffff,'abcde'))
            else:
                value = lut(mask,'abcdef')
        return self.b.invert(value) if inverse else value

    def clocked(self, name, clock, *, bypass=False):
        kind, params, pins = self.cell(name)
        need(kind == 'tennm_ff' and set(params) <= {'power_up','is_wysiwyg','bypassed'} and
             params['is_wysiwyg'] == '"true"' and params.get('bypassed','"false"') ==
             ('"true"' if bypass else '"false"') and pins['clk'] == clock and
             (pins['devclrn'], pins['devpor']) == ('devclrn','devpor') and
             [self.signal(pins[p]) for p in ('clrn','aload','sload','sclr1')] == [1,0,0,0],
             "unexpected fitted FF mode, clock or controls " + name)
        return pins

    def replicas(self, names, clock):
        for name in sorted(names):
            copy = name + '~DUPLICATE'
            a = self.clocked(name, clock)
            b = self.clocked(copy, clock)
            need(self.cell(name)[1] == self.cell(copy)[1] and a.keys() == b.keys() and
                 all(self.resolve(a[p]) == self.resolve(b[p]) for p in a if p != 'q'),
                 "physical replica has a different input or mode " + copy)
