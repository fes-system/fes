// SPDX-License-Identifier: GPL-3.0-or-later

package de25runtime_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestNoOSSpecificImports(t *testing.T) {
	forbiddenExact := map[string]bool{
		"C":                  true,
		"syscall":            true,
		"golang.org/x/sys/unix": true,
		"modernc.org/sqlite": true,
	}
	forbiddenPrefixes := []string{
		"github.com/usbarmory/tamago",
		"github.com/fes-system/fes/platform/embedded/fesos",
		"modernc.org/sqlite/",
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			val, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if forbiddenExact[val] {
				t.Errorf("%s imports forbidden package %q (ADR 0019)", p, val)
			}
			for _, prefix := range forbiddenPrefixes {
				if val == prefix || strings.HasPrefix(val, prefix+"/") || (strings.HasSuffix(prefix, "/") && strings.HasPrefix(val, prefix)) {
					t.Errorf("%s imports forbidden package %q (ADR 0019)", p, val)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk platform/de25runtime: %v", err)
	}
}
