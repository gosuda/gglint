package finding

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"strings"
)

type positionedContentToken struct {
	text   string
	line   int
	column int
}

func scanPositionedTokenLines(lines []string) [][]positionedContentToken {
	src := strings.Join(lines, "\n")
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var scan scanner.Scanner
	scan.Init(file, []byte(src), nil, scanner.ScanComments)
	out := make([][]positionedContentToken, len(lines))
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			return out
		}
		text, ok := scannedContentText(tok, lit)
		if !ok {
			continue
		}
		position := fset.PositionFor(pos, false)
		line := position.Line - 1
		if line < 0 || line >= len(out) {
			continue
		}
		out[line] = append(out[line], positionedContentToken{text: text, line: position.Line, column: position.Column})
	}
}

func scannedContentText(tok token.Token, lit string) (string, bool) {
	if tok == token.ILLEGAL || tok == token.COMMENT || (tok == token.SEMICOLON && lit == "\n") {
		return "", false
	}
	if lit != "" {
		return lit, true
	}
	return tok.String(), true
}

func positionedTokenTexts(lines [][]positionedContentToken) [][]string {
	out := make([][]string, len(lines))
	for line, tokens := range lines {
		for _, token := range tokens {
			out[line] = append(out[line], token.text)
		}
	}
	return out
}

type controlBlock struct {
	lbrace sourcePosition
	start  sourcePosition
	end    sourcePosition
}

type sourcePosition struct {
	line   int
	column int
}

func parseControlBlocks(lines []string) ([]controlBlock, bool) {
	src := strings.Join(lines, "\n")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "diff.go", src, 0)
	if err != nil {
		return nil, false
	}
	var blocks []controlBlock
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.IfStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		case *ast.ForStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		case *ast.RangeStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		case *ast.SwitchStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		case *ast.TypeSwitchStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		case *ast.SelectStmt:
			blocks = appendControlBlock(blocks, fset, n.Body)
		}
		return true
	})
	return blocks, true
}

func appendControlBlock(blocks []controlBlock, fset *token.FileSet, body *ast.BlockStmt) []controlBlock {
	if body == nil {
		return blocks
	}
	return append(blocks, controlBlock{
		lbrace: controlPosition(fset, body.Lbrace),
		start:  controlPosition(fset, body.Pos()),
		end:    controlPosition(fset, body.End()),
	})
}

func controlPosition(fset *token.FileSet, pos token.Pos) sourcePosition {
	position := fset.PositionFor(pos, false)
	return sourcePosition{line: position.Line, column: position.Column}
}

func controlOwnership(lines []string, tokenLines [][]positionedContentToken, headerLine, opening, needleLine int, needleSpans []tokenSeqRange) (parsed, contains bool) {
	blocks, ok := parseControlBlocks(lines)
	if !ok || opening >= len(tokenLines[headerLine]) {
		return false, false
	}
	candidate := controlBlockAtBrace(blocks, tokenLines[headerLine][opening])
	if candidate < 0 {
		return false, false
	}
	return true, needleInControlBlock(blocks, candidate, tokenLines[needleLine], needleSpans)
}

func controlBlockAtBrace(blocks []controlBlock, brace positionedContentToken) int {
	for index, block := range blocks {
		if block.lbrace.line == brace.line && block.lbrace.column == brace.column {
			return index
		}
	}
	return -1
}

func needleInControlBlock(blocks []controlBlock, candidate int, tokens []positionedContentToken, spans []tokenSeqRange) bool {
	for _, span := range spans {
		if span.start >= len(tokens) {
			continue
		}
		needle := tokens[span.start]
		pos := sourcePosition{line: needle.line, column: needle.column}
		if controlBlockContains(blocks, candidate, pos) {
			return true
		}
	}
	return false
}

func controlBlockContains(blocks []controlBlock, candidate int, pos sourcePosition) bool {
	outer := blocks[candidate]
	if !positionWithin(pos, outer) {
		return false
	}
	for index, inner := range blocks {
		if index != candidate && positionWithin(pos, inner) && blockWithin(inner, outer) {
			return false
		}
	}
	return true
}

func positionWithin(pos sourcePosition, block controlBlock) bool {
	return !positionBefore(pos, block.start) && positionBefore(pos, block.end)
}

func blockWithin(inner, outer controlBlock) bool {
	return !positionBefore(inner.start, outer.start) && positionBefore(inner.end, outer.end)
}

func positionBefore(a, b sourcePosition) bool {
	return a.line < b.line || (a.line == b.line && a.column < b.column)
}
