package sst1

import (
	"encoding/binary"
	"errors"
	"testing"
)

type fake struct {
	id, state, accepted, issued, credits uint32
	writes                               [][2]uint32
	fail                                 uint32
}

func fresh() *fake { return &fake{id: identity, state: 1, credits: Capacity, fail: 99} }
func (f *fake) Read32(a uint32) (uint32, error) {
	if f.fail == a {
		return 0, errBus
	}
	switch a {
	case 0:
		return f.id, nil
	case 4:
		return f.credits, nil
	case 16:
		return f.state, nil
	case 20:
		return f.accepted, nil
	case 24:
		return f.issued, nil
	case 28:
		return 0x1ffff23f, nil
	}
	panic(a)
}

var errBus = errors.New("bus error")

func (f *fake) Write32(a, v uint32) error {
	if f.fail == a {
		return errBus
	}
	f.writes = append(f.writes, [2]uint32{a, v})
	switch a {
	case 8:
		if f.state&4 != 0 || f.credits == 0 {
			panic("overrun")
		}
		f.state |= 4
	case 12:
		if f.state&4 == 0 {
			panic("no address")
		}
		f.state &^= 4
		f.state |= 16
		f.credits--
		f.accepted++
	case 16:
		if v != 1 || f.state&2 != 0 || f.state&4 != 0 {
			panic("bad start")
		}
		f.state |= 2
	default:
		panic(a)
	}
	return nil
}

func TestDelivery(t *testing.T) {
	f := fresh()
	p, err := Open(f)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8*(Capacity+1))
	for i := 0; i < len(b); i += 8 {
		binary.LittleEndian.PutUint32(b[i:], 0x120)
		binary.LittleEndian.PutUint32(b[i+4:], uint32(i)^0xa5c3b4ff)
	}
	if n, e := p.Post(nil); n != 0 || e != nil || len(f.writes) != 0 {
		t.Fatal(n, e)
	}
	if n, e := p.Post(b); n != 16384 || e != nil {
		t.Fatal(n, e)
	}
	if n, e := p.Post(b[16384:]); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	if len(f.writes) != 4097 || f.writes[4096] != [2]uint32{16, 1} {
		t.Fatal("doorbell")
	}
	f.credits = 1
	f.issued++
	if n, e := p.Post(b[16384:]); n != 8 || e != nil {
		t.Fatal(n, e)
	}
	if idle, e := p.Drained(); idle || e != nil {
		t.Fatal(idle, e)
	}
	f.issued = f.accepted
	if idle, e := p.Drained(); idle || e != nil {
		t.Fatal("card still rendering")
	}
	f.state = 3
	if idle, e := p.Drained(); !idle || e != nil {
		t.Fatal(idle, e)
	}
	for i := 0; i <= Capacity; i++ {
		j := i * 2
		if i == Capacity {
			j++
		}
		if f.writes[j] != [2]uint32{8, 0x120} || f.writes[j+1] != [2]uint32{12, uint32(i*8) ^ 0xa5c3b4ff} {
			t.Fatal(i)
		}
	}
	f.accepted = 0
	if _, e := p.Post(b); e != ErrSession {
		t.Fatal("session changed")
	}
}

func TestAbort(t *testing.T) {
	for _, offset := range []uint32{0, 4, 8, 12, 16, 20, 24} {
		f := fresh()
		if offset == 0 {
			f.fail = 0
			if _, e := Open(f); e != errBus {
				t.Fatal(e)
			}
			continue
		}
		p, _ := Open(f)
		f.fail = offset
		if offset == 24 {
			if _, e := p.Drained(); e != errBus {
				t.Fatal(e)
			}
		} else if _, e := p.Post(make([]byte, 8)); e != errBus {
			t.Fatal(offset, e)
		}
		f.fail = 99
		if _, e := p.Post(nil); e != ErrSession {
			t.Fatal("reused failed producer")
		}
	}
	for _, b := range [][]byte{{1}, {1, 0, 0, 0, 0, 0, 0, 0}, {0, 0, 0, 1, 0, 0, 0, 0}} {
		f := fresh()
		p, _ := Open(f)
		if _, e := p.Post(b); e != ErrRecord || len(f.writes) != 0 {
			t.Fatal(b, e)
		}
	}
	for _, state := range []uint32{0, 3, 5, 9} {
		f := fresh()
		f.state = state
		if _, e := Open(f); e != ErrSession {
			t.Fatal(state, e)
		}
	}
	f := fresh()
	f.id = 0
	if _, e := Open(f); e != ErrSession {
		t.Fatal(e)
	}
}
