// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// paceFile is the one file allowed to hold pace arithmetic.
const paceFile = "pace.go"

// paceNames are function names that would mean a second pace implementation.
var paceNames = regexp.MustCompile(`(?i)pace|pressure|elapsed|expected|classify|profileWeight`)

// TestPaceMathHasOneHome fails if pace maths appears in a non-test Go file
// other than pace.go: logarithms (pressure), reads of the burn profile's
// weekday shares (profile integration), weekday arithmetic outside profile
// learning, or a function whose name says it computes pace, pressure or
// elapsed time. Writing shares is allowed (burn_profile.go learns them).
func TestPaceMathHasOneHome(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(paceFile); err != nil {
		t.Errorf("%s is missing: %v", paceFile, err)
	}
	fset := token.NewFileSet()
	found := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Shares written by assignment (learning) are not reads.
		written := map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				for _, lhs := range as.Lhs {
					if ix, ok := lhs.(*ast.IndexExpr); ok {
						written[ix.X] = true
					}
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			var what string
			switch n := n.(type) {
			case *ast.SelectorExpr:
				pkg, _ := n.X.(*ast.Ident)
				switch {
				case pkg != nil && pkg.Name == "math" && (strings.HasPrefix(n.Sel.Name, "Log") || n.Sel.Name == "Exp"):
					what = "math." + n.Sel.Name
				case n.Sel.Name == "Shares" && !written[n]:
					what = "read of weekday shares"
				case n.Sel.Name == "Weekday" && name != "burn_profile.go":
					what = "weekday arithmetic"
				}
			case *ast.FuncDecl:
				if paceNames.MatchString(n.Name.Name) {
					what = "func " + n.Name.Name
				}
			}
			if what == "" {
				return true
			}
			if name == paceFile {
				found[what] = true
				return true
			}
			t.Errorf("%s: %s outside %s", fset.Position(n.Pos()), what, paceFile)
			return true
		})
	}
	// Positive control: the scanner sees the real implementation in pace.go.
	for _, want := range []string{"math.Log", "read of weekday shares", "weekday arithmetic", "func Pressure", "func ClassifyWindow", "func PaceLinePoints"} {
		if !found[want] {
			t.Errorf("scanner did not find %s in %s; the guard is blind", want, paceFile)
		}
	}
}
