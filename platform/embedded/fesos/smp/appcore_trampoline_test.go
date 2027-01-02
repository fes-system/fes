// SPDX-License-Identifier: GPL-3.0-or-later

package smp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// TestAppCoreTrampolineBranchTargets verifies that the conditional error
// branches in writeTrampoline's media ring helpers land directly on
// `mov w0, #-1; ret` (0x12800000, 0xd65f03c0).
func TestAppCoreTrampolineBranchTargets(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "appcore_mmu_tamago.go", nil, 0)
	if err != nil {
		t.Fatalf("parse appcore_mmu_tamago.go: %v", err)
	}
	slices := map[string][]uint32{}
	ast.Inspect(file, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			return true
		}
		ident, ok := assign.Lhs[0].(*ast.Ident)
		if !ok || (ident.Name != "subInsns" && ident.Name != "pollInsns") {
			return true
		}
		lit, ok := assign.Rhs[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		var insns []uint32
		for _, elt := range lit.Elts {
			bl, ok := elt.(*ast.BasicLit)
			if !ok || bl.Kind != token.INT {
				t.Fatalf("%s contains non-int literal %T", ident.Name, elt)
			}
			val, err := strconv.ParseUint(bl.Value, 0, 32)
			if err != nil {
				t.Fatalf("%s literal %q: %v", ident.Name, bl.Value, err)
			}
			insns = append(insns, uint32(val))
		}
		slices[ident.Name] = insns
		return true
	})

	cases := []struct {
		name string
		cond uint32 // low 4 bits of AArch64 B.cond
	}{
		{name: "subInsns", cond: 0x2},  // b.hs full
		{name: "pollInsns", cond: 0x0}, // b.eq empty
	}
	for _, tc := range cases {
		insns := slices[tc.name]
		if len(insns) == 0 {
			t.Fatalf("missing %s in appcore_mmu_tamago.go", tc.name)
		}
		found := false
		for i, insn := range insns {
			if (insn & 0xff000010) != 0x54000000 {
				continue
			}
			if (insn & 0xf) != tc.cond {
				t.Fatalf("%s[%d] = %#010x: cond %#x, want %#x", tc.name, i, insn, insn&0xf, tc.cond)
			}
			imm19 := int32((insn >> 5) & 0x7ffff)
			if imm19&(1<<18) != 0 {
				imm19 -= 1 << 19
			}
			target := i + int(imm19)
			if target < 0 || target+1 >= len(insns) {
				t.Fatalf("%s[%d] = %#010x: branch target %d out of range [0, %d)", tc.name, i, insn, target, len(insns)-1)
			}
			if insns[target] != 0x12800000 || insns[target+1] != 0xd65f03c0 {
				t.Fatalf("%s[%d] = %#010x: branches to [%#010x, %#010x] at index %d, want [mov w0,#-1; ret]",
					tc.name, i, insn, insns[target], insns[target+1], target)
			}
			found = true
		}
		if !found {
			t.Fatalf("%s: no B.cond instruction found", tc.name)
		}
	}
}
