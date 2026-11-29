package workbook

import (
	"strconv"
	"strings"
)

// colName renders a zero-based column index as A1-style letters (0->A, 25->Z,
// 26->AA). It is the inverse of parseA1's column decoding.
func colName(col int) string {
	n := col + 1
	var b []byte
	for n > 0 {
		n--
		b = append([]byte{byte('A' + n%26)}, b...)
		n /= 26
	}
	return string(b)
}

// renderNode serializes an AST back to formula text (without the leading "=").
// Binary subexpressions are always parenthesized so the result reparses to the same
// tree regardless of operator precedence; this keeps structural rewrites lossless.
func renderNode(n node) string {
	switch x := n.(type) {
	case numberLit:
		return strconv.FormatFloat(x.v, 'f', -1, 64)
	case stringLit:
		return "\"" + strings.ReplaceAll(x.v, "\"", "\"\"") + "\""
	case boolLit:
		if x.v {
			return "TRUE"
		}
		return "FALSE"
	case cellRef:
		return colName(x.col) + strconv.Itoa(x.row+1)
	case rangeRef:
		return colName(x.c1) + strconv.Itoa(x.r1+1) + ":" + colName(x.c2) + strconv.Itoa(x.r2+1)
	case refError:
		return "#REF!"
	case unaryExpr:
		return x.op + renderNode(x.x)
	case binaryExpr:
		return "(" + renderNode(x.l) + x.op + renderNode(x.r) + ")"
	case callExpr:
		parts := make([]string, len(x.args))
		for i, a := range x.args {
			parts[i] = renderNode(a)
		}
		return x.name + "(" + strings.Join(parts, ",") + ")"
	default:
		return ""
	}
}

// shiftFormula rewrites a formula's references so they follow a structural row or
// column insert/delete. axis is "row" or "col"; index is the band start (zero-based);
// count is the band size; insert selects insertion vs deletion. A reference into a
// deleted band becomes #REF!. The formula is returned with its leading "=".
func shiftFormula(formula, axis string, index, count int, insert bool) string {
	ast, err := parseFormula(formula)
	if err != nil {
		return formula
	}
	return "=" + renderNode(shiftNode(ast, axis, index, count, insert))
}

func shiftNode(n node, axis string, index, count int, insert bool) node {
	switch x := n.(type) {
	case cellRef:
		if axis == "row" {
			nr, del := mapCoord(x.row, index, count, insert)
			if del {
				return refError{}
			}
			return cellRef{row: nr, col: x.col}
		}
		nc, del := mapCoord(x.col, index, count, insert)
		if del {
			return refError{}
		}
		return cellRef{row: x.row, col: nc}
	case rangeRef:
		r1, c1, r2, c2 := x.r1, x.c1, x.r2, x.c2
		if r1 > r2 {
			r1, r2 = r2, r1
		}
		if c1 > c2 {
			c1, c2 = c2, c1
		}
		if axis == "row" {
			nr1, nr2, del := mapRange(r1, r2, index, count, insert)
			if del {
				return refError{}
			}
			return rangeRef{r1: nr1, c1: c1, r2: nr2, c2: c2}
		}
		nc1, nc2, del := mapRange(c1, c2, index, count, insert)
		if del {
			return refError{}
		}
		return rangeRef{r1: r1, c1: nc1, r2: r2, c2: nc2}
	case unaryExpr:
		return unaryExpr{op: x.op, x: shiftNode(x.x, axis, index, count, insert)}
	case binaryExpr:
		return binaryExpr{
			op: x.op,
			l:  shiftNode(x.l, axis, index, count, insert),
			r:  shiftNode(x.r, axis, index, count, insert),
		}
	case callExpr:
		args := make([]node, len(x.args))
		for i, a := range x.args {
			args[i] = shiftNode(a, axis, index, count, insert)
		}
		return callExpr{name: x.name, args: args}
	default:
		return n
	}
}

// mapCoord maps one coordinate through an insert/delete. deleted reports whether the
// coordinate fell inside a deleted band (its returned value is then meaningless).
func mapCoord(v, index, count int, insert bool) (int, bool) {
	if insert {
		if v >= index {
			return v + count, false
		}
		return v, false
	}
	if v < index {
		return v, false
	}
	if v < index+count {
		return index, true
	}
	return v - count, false
}

// mapRange maps an inclusive [a,b] span (a<=b) along one axis. On deletion the start
// clamps to the first surviving index and the end to the last surviving index before
// the band; a span wholly inside the band is deleted (deleted=true).
func mapRange(a, b, index, count int, insert bool) (int, int, bool) {
	if insert {
		na, nb := a, b
		if a >= index {
			na = a + count
		}
		if b >= index {
			nb = b + count
		}
		return na, nb, false
	}
	na := a
	if a >= index {
		if a < index+count {
			na = index
		} else {
			na = a - count
		}
	}
	nb := b
	if b >= index {
		if b < index+count {
			nb = index - 1
		} else {
			nb = b - count
		}
	}
	if na > nb {
		return 0, 0, true
	}
	return na, nb, false
}

// rewriteFormulas shifts every formula cell's references in a sheet after a
// structural row/column edit so formulas stay attached to their surviving targets.
func rewriteFormulas(s *Sheet, axis string, index, count int, insert bool) {
	for _, c := range s.Cells {
		if c.Formula != "" {
			c.Formula = shiftFormula(c.Formula, axis, index, count, insert)
		}
	}
}

// shiftedInsertExceeds reports whether any reference in the AST would move beyond
// maxCoordinate under an insert band. References to blank cells count too: a
// stored formula must always reparse, so an accepted snapshot stays valid and
// editable (GROVE-116).
func shiftedInsertExceeds(n node, axis string, index, count int) bool {
	switch x := n.(type) {
	case cellRef:
		if axis == "row" {
			nr, _ := mapCoord(x.row, index, count, true)
			return nr > maxCoordinate
		}
		nc, _ := mapCoord(x.col, index, count, true)
		return nc > maxCoordinate
	case rangeRef:
		r1, c1, r2, c2 := x.r1, x.c1, x.r2, x.c2
		if r1 > r2 {
			r1, r2 = r2, r1
		}
		if c1 > c2 {
			c1, c2 = c2, c1
		}
		if axis == "row" {
			nr1, nr2, _ := mapRange(r1, r2, index, count, true)
			return nr1 > maxCoordinate || nr2 > maxCoordinate
		}
		nc1, nc2, _ := mapRange(c1, c2, index, count, true)
		return nc1 > maxCoordinate || nc2 > maxCoordinate
	case unaryExpr:
		return shiftedInsertExceeds(x.x, axis, index, count)
	case binaryExpr:
		return shiftedInsertExceeds(x.l, axis, index, count) || shiftedInsertExceeds(x.r, axis, index, count)
	case callExpr:
		for _, a := range x.args {
			if shiftedInsertExceeds(a, axis, index, count) {
				return true
			}
		}
	}
	return false
}

// checkShiftedInsertRefs rejects an insert before mutation when a formula
// reference would shift past the coordinate limit, mirroring the stored-cell
// check so both runtimes produce the same outcome (GROVE-116).
func checkShiftedInsertRefs(s *Sheet, axis string, index, count int) error {
	for _, c := range s.Cells {
		if c.Formula == "" {
			continue
		}
		ast, err := parseFormula(c.Formula)
		if err != nil {
			continue // stored formulas are already schema-validated
		}
		if shiftedInsertExceeds(ast, axis, index, count) {
			if axis == "row" {
				return errf(CodeInvalidOffset, "row insert would exceed the coordinate limit")
			}
			return errf(CodeInvalidOffset, "column insert would exceed the coordinate limit")
		}
	}
	return nil
}