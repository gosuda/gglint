package vettool

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/scanner"
	"go/token"
	"math"
	"slices"
	"strings"
)

type directive struct {
	slash     token.Pos
	end       token.Pos
	tokens    []string
	reason    string
	malformed bool
	first     int
	last      int
	matched   map[string]bool
}

func (d *directive) bare() bool {
	return !d.malformed && len(d.tokens) == 0
}

func (d *directive) covers(line int) bool {
	return d.first <= line && line <= d.last
}

func parseDirective(text string) (directive, bool) {
	body, ok := strings.CutPrefix(text, "//")
	if !ok {
		return directive{}, false
	}
	spaced := strings.TrimLeft(body, " \t")
	rest, ok := strings.CutPrefix(spaced, "nolint")
	if !ok || rest != "" && strings.IndexByte(":\t ", rest[0]) < 0 {
		return directive{}, false
	}
	if spaced != body {
		return directive{malformed: true}, true
	}
	if spec, named := strings.CutPrefix(rest, ":"); named {
		return parseNamed(spec), true
	}
	reason, ok := reasonOf(strings.TrimSpace(rest))
	return directive{reason: reason, malformed: !ok}, true
}

func parseNamed(spec string) directive {
	names, tail := spec, ""
	if i := strings.IndexAny(spec, " \t"); i >= 0 {
		names, tail = spec[:i], spec[i+1:]
	}
	tokens := strings.Split(names, ",")
	reason, ok := reasonOf(strings.TrimSpace(tail))
	if !ok || slices.Contains(tokens, "") {
		return directive{malformed: true}
	}
	return directive{tokens: tokens, reason: reason}
}

func reasonOf(tail string) (reason string, ok bool) {
	if tail == "" {
		return "", true
	}
	rest, ok := strings.CutPrefix(tail, "//")
	return strings.TrimSpace(rest), ok
}

func collectDirectives(fset *token.FileSet, file *ast.File, src []byte) ([]*directive, error) {
	tf := fset.File(file.FileStart)
	var out []*directive
	for _, group := range file.Comments {
		for _, c := range group.List {
			d, ok := parseDirective(c.Text)
			if !ok {
				continue
			}
			if !sameDirective(tf, src, c) {
				return nil, fmt.Errorf("read directives in %s: comment changed since parsing", tf.Name())
			}
			d.slash, d.end = c.Slash, c.End()
			d.first, d.last = scopeOf(fset, file, src, c)
			d.matched = map[string]bool{}
			out = append(out, &d)
		}
	}
	if !sameDirectivePositions(tf, src, out) {
		return nil, fmt.Errorf("read directives in %s: directive positions changed since parsing", tf.Name())
	}
	return out, nil
}

// A new directive can replace a comment or whitespace without changing
// the file size. Scan candidate files so strings and block comments that
// mention nolint never count as new directives.
func sameDirectivePositions(tf *token.File, src []byte, want []*directive) bool {
	if !bytes.Contains(src, []byte("nolint")) && !bytes.Contains(src, []byte{'\r'}) {
		return len(want) == 0
	}
	var s scanner.Scanner
	current := token.NewFileSet().AddFile(tf.Name(), tf.Base(), len(src))
	s.Init(current, src, nil, scanner.ScanComments)
	for {
		pos, tok, text := s.Scan()
		if tok == token.EOF {
			return len(want) == 0
		}
		if tok != token.COMMENT {
			continue
		}
		if _, ok := parseDirective(text); !ok {
			continue
		}
		if len(want) == 0 || pos != want[0].slash {
			return false
		}
		want = want[1:]
	}
}

func sameDirective(tf *token.File, src []byte, c *ast.Comment) bool {
	if c.Slash < tf.Pos(0) || c.End() > tf.Pos(tf.Size()) {
		return false
	}
	offset := tf.Offset(c.Slash)
	start := tf.Offset(tf.LineStart(tf.PositionFor(c.Slash, false).Line))
	if start > 0 && src[start-1] != '\n' || bytes.IndexByte(src[start:offset], '\n') >= 0 {
		return false
	}
	line, _, _ := bytes.Cut(src[offset:], []byte{'\n'})
	// go/scanner removes carriage returns from line comments.
	if bytes.IndexByte(line, '\r') >= 0 {
		line = bytes.ReplaceAll(line, []byte{'\r'}, nil)
	}
	return string(line) == c.Text
}

func scopeOf(fset *token.FileSet, file *ast.File, src []byte, c *ast.Comment) (first, last int) {
	line := fset.PositionFor(c.Slash, false).Line
	if c.Slash < file.Package {
		return 1, math.MaxInt
	}
	if trailing(fset, src, c) {
		return line, line
	}
	next := nextNode(file, c.End())
	if next == nil {
		return 0, -1
	}
	return fset.PositionFor(next.Pos(), false).Line, fset.PositionFor(next.End(), false).Line
}

func trailing(fset *token.FileSet, src []byte, c *ast.Comment) bool {
	tf := fset.File(c.Slash)
	line := tf.PositionFor(c.Slash, false).Line
	before := src[tf.Offset(tf.LineStart(line)):tf.Offset(c.Slash)]
	return len(bytes.TrimSpace(before)) > 0
}

func nextNode(file *ast.File, after token.Pos) ast.Node {
	// Only lists containing the directive can own it. The innermost
	// such list wins even when it has no remaining members.
	var next ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || n.Pos() >= after || n.End() <= after {
			return false
		}
		if owner, ok := listOwner(n, after); ok {
			next = owner
		}
		return true
	})
	return next
}

func listOwner(n ast.Node, after token.Pos) (ast.Node, bool) {
	switch x := n.(type) {
	case *ast.File:
		return nextInList(x.Decls, after), true
	case *ast.BlockStmt:
		return nextInList(x.List, after), true
	case *ast.LabeledStmt:
		if x.Stmt.Pos() >= after {
			return x.Stmt, true
		}
	case *ast.GenDecl:
		if x.Lparen.IsValid() {
			return nextInList(x.Specs, after), true
		}
	case *ast.FieldList:
		return nextInList(x.List, after), true
	}
	return nil, false
}

func nextInList[N ast.Node](nodes []N, after token.Pos) ast.Node {
	i, _ := slices.BinarySearchFunc(nodes, after, func(n N, pos token.Pos) int {
		return cmp.Compare(n.Pos(), pos)
	})
	// A clause ends at its last statement in the AST. A comment between
	// that statement and the next case still belongs to the first clause.
	if i > 0 {
		switch prev := ast.Node(nodes[i-1]).(type) {
		case *ast.CaseClause:
			return nextInList(prev.Body, after)
		case *ast.CommClause:
			return nextInList(prev.Body, after)
		}
	}
	if i == len(nodes) {
		return nil
	}
	return nodes[i]
}
