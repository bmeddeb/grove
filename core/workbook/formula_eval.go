package workbook

import (
	"math"
	"strings"
)

// maxRangeCells bounds a single range reference so a malformed or hostile formula
// cannot force unbounded evaluation.
const maxRangeCells = 1 << 20

// evalNode evaluates an AST node. resolve returns the current value of a same-sheet
// cell (nil for an empty cell). A range node yields []any; errors yield formulaError.
func evalNode(n node, resolve func(row, col int) any) any {
	switch x := n.(type) {
	case numberLit:
		return x.v
	case cellRef:
		return resolve(x.row, x.col)
	case rangeRef:
		r1, r2 := x.r1, x.r2
		c1, c2 := x.c1, x.c2
		if r1 > r2 {
			r1, r2 = r2, r1
		}
		if c1 > c2 {
			c1, c2 = c2, c1
		}
		if (r2-r1+1)*(c2-c1+1) > maxRangeCells {
			return errValue
		}
		var out []any
		for r := r1; r <= r2; r++ {
			for c := c1; c <= c2; c++ {
				out = append(out, resolve(r, c))
			}
		}
		return out
	case unaryExpr:
		v := evalNode(x.x, resolve)
		if fe, ok := v.(formulaError); ok {
			return fe
		}
		if _, ok := v.([]any); ok {
			return errValue
		}
		f, fe := toNumber(v)
		if fe != "" {
			return fe
		}
		if x.op == "-" {
			return -f
		}
		return f
	case binaryExpr:
		return evalBinary(x, resolve)
	case callExpr:
		return evalCall(x, resolve)
	default:
		return errValue
	}
}

func evalBinary(x binaryExpr, resolve func(row, col int) any) any {
	l := evalNode(x.l, resolve)
	if fe, ok := l.(formulaError); ok {
		return fe
	}
	r := evalNode(x.r, resolve)
	if fe, ok := r.(formulaError); ok {
		return fe
	}
	if _, ok := l.([]any); ok {
		return errValue
	}
	if _, ok := r.([]any); ok {
		return errValue
	}
	if isComparison(x.op) {
		return evalComparison(x.op, l, r)
	}
	lf, le := toNumber(l)
	if le != "" {
		return le
	}
	rf, re := toNumber(r)
	if re != "" {
		return re
	}
	switch x.op {
	case "+":
		return lf + rf
	case "-":
		return lf - rf
	case "*":
		return lf * rf
	case "/":
		if rf == 0 {
			return errDiv0
		}
		return lf / rf
	default:
		return errValue
	}
}

func evalComparison(op string, l, r any) any {
	switch op {
	case "=":
		return equalValues(l, r)
	case "<>":
		return !equalValues(l, r)
	}
	// Ordering comparisons require two numbers or two strings.
	if lf, ok := numericOnly(l); ok {
		if rf, ok2 := numericOnly(r); ok2 {
			return compareOrder(op, lf, rf)
		}
	}
	if ls, ok := l.(string); ok {
		if rs, ok2 := r.(string); ok2 {
			return compareOrder(op, float64(strings.Compare(ls, rs)), 0)
		}
	}
	return errValue
}

func compareOrder(op string, l, r float64) bool {
	switch op {
	case "<":
		return l < r
	case ">":
		return l > r
	case "<=":
		return l <= r
	case ">=":
		return l >= r
	default:
		return false
	}
}

func equalValues(l, r any) bool {
	if l == nil || r == nil {
		return l == nil && r == nil
	}
	if lf, ok := numericOnly(l); ok {
		if rf, ok2 := numericOnly(r); ok2 {
			return lf == rf
		}
	}
	switch lv := l.(type) {
	case bool:
		rv, ok := r.(bool)
		return ok && lv == rv
	case string:
		rv, ok := r.(string)
		return ok && lv == rv
	}
	return false
}

func evalCall(x callExpr, resolve func(row, col int) any) any {
	switch x.name {
	case "IF":
		if len(x.args) != 3 {
			return errValue
		}
		cond := evalNode(x.args[0], resolve)
		if fe, ok := cond.(formulaError); ok {
			return fe
		}
		if _, ok := cond.([]any); ok {
			return errValue
		}
		truthy, fe := toBool(cond)
		if fe != "" {
			return fe
		}
		if truthy {
			return evalNode(x.args[1], resolve)
		}
		return evalNode(x.args[2], resolve)
	case "SUM", "AVERAGE", "MIN", "MAX", "COUNT":
		vals, fe := flattenArgs(x.args, resolve)
		if fe != "" {
			return fe
		}
		return aggregate(x.name, vals)
	case "ABS":
		if len(x.args) != 1 {
			return errValue
		}
		f, fe := scalarArg(x.args[0], resolve)
		if fe != "" {
			return fe
		}
		return math.Abs(f)
	case "ROUND":
		if len(x.args) < 1 || len(x.args) > 2 {
			return errValue
		}
		f, fe := scalarArg(x.args[0], resolve)
		if fe != "" {
			return fe
		}
		digits := 0
		if len(x.args) == 2 {
			d, fe := scalarArg(x.args[1], resolve)
			if fe != "" {
				return fe
			}
			digits = int(d)
		}
		return roundHalfAway(f, digits)
	default:
		return errName
	}
}

// flattenArgs evaluates arguments and expands ranges into a flat value list,
// propagating the first error encountered.
func flattenArgs(args []node, resolve func(row, col int) any) ([]any, formulaError) {
	var vals []any
	for _, a := range args {
		v := evalNode(a, resolve)
		if fe, ok := v.(formulaError); ok {
			return nil, fe
		}
		if rng, ok := v.([]any); ok {
			for _, rv := range rng {
				if fe, ok := rv.(formulaError); ok {
					return nil, fe
				}
				vals = append(vals, rv)
			}
			continue
		}
		vals = append(vals, v)
	}
	return vals, ""
}

func scalarArg(n node, resolve func(row, col int) any) (float64, formulaError) {
	v := evalNode(n, resolve)
	if fe, ok := v.(formulaError); ok {
		return 0, fe
	}
	if _, ok := v.([]any); ok {
		return 0, errValue
	}
	return toNumber(v)
}

func aggregate(name string, vals []any) any {
	sum := 0.0
	count := 0
	min, max := 0.0, 0.0
	for _, v := range vals {
		f, ok := numericOnly(v)
		if !ok {
			continue
		}
		if count == 0 {
			min, max = f, f
		} else {
			min = math.Min(min, f)
			max = math.Max(max, f)
		}
		sum += f
		count++
	}
	switch name {
	case "SUM":
		return sum
	case "COUNT":
		return float64(count)
	case "AVERAGE":
		if count == 0 {
			return errDiv0
		}
		return sum / float64(count)
	case "MIN":
		return min
	case "MAX":
		return max
	default:
		return errName
	}
}

func toBool(v any) (bool, formulaError) {
	switch x := v.(type) {
	case bool:
		return x, ""
	case nil:
		return false, ""
	case formulaError:
		return false, x
	default:
		f, fe := toNumber(v)
		if fe != "" {
			return false, fe
		}
		return f != 0, ""
	}
}

// roundHalfAway rounds to digits decimal places, halves away from zero (the common
// spreadsheet ROUND behavior).
func roundHalfAway(f float64, digits int) float64 {
	shift := math.Pow(10, float64(digits))
	if f < 0 {
		return -math.Floor(-f*shift+0.5) / shift
	}
	return math.Floor(f*shift+0.5) / shift
}