package workbook

import (
	"fmt"
	"strconv"
	"strings"
)

// AST node types for a parsed formula expression.
type (
	numberLit struct{ v float64 }
	stringLit struct{ v string }
	boolLit   struct{ v bool }
	cellRef   struct{ row, col int }
	rangeRef  struct{ r1, c1, r2, c2 int }
	unaryExpr struct {
		op string
		x  node
	}
	binaryExpr struct {
		op   string
		l, r node
	}
	callExpr struct {
		name string
		args []node
	}
	// refError is a reference deleted by a structural row/column edit. It renders as
	// the literal "#REF!" and evaluates to the #REF! cell error.
	refError struct{}
)

type node interface{}

type tokKind int

const (
	tEOF tokKind = iota
	tNumber
	tString
	tCell
	tIdent
	tOp
	tRefErr
)

type token struct {
	kind tokKind
	text string
	num  float64
}

// parseFormula parses a formula string (beginning with "=") into an AST. A parse
// error means the formula is malformed; the command layer rejects it.
func parseFormula(formula string) (node, error) {
	body := strings.TrimPrefix(formula, "=")
	toks, err := lexFormula(body)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.cur().kind != tEOF {
		return nil, fmt.Errorf("unexpected token %q", p.cur().text)
	}
	return n, nil
}

func lexFormula(s string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(s) {
		ch := s[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			i++
		case ch >= '0' && ch <= '9' || ch == '.':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				j++
			}
			f, err := strconv.ParseFloat(s[i:j], 64)
			if err != nil {
				return nil, fmt.Errorf("invalid number %q", s[i:j])
			}
			toks = append(toks, token{kind: tNumber, num: f, text: s[i:j]})
			i = j
		case ch == '"':
			// A string literal runs to the next unescaped quote; a doubled quote ("")
			// is an embedded literal quote. The token text holds the decoded value.
			j := i + 1
			var sb strings.Builder
			for j < len(s) {
				if s[j] == '"' {
					if j+1 < len(s) && s[j+1] == '"' {
						sb.WriteByte('"')
						j += 2
						continue
					}
					break
				}
				sb.WriteByte(s[j])
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string literal")
			}
			toks = append(toks, token{kind: tString, text: sb.String()})
			i = j + 1
		case ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z':
			j := i
			for j < len(s) && (s[j] >= 'A' && s[j] <= 'Z' || s[j] >= 'a' && s[j] <= 'z') {
				j++
			}
			letters := s[i:j]
			k := j
			for k < len(s) && s[k] >= '0' && s[k] <= '9' {
				k++
			}
			if k > j {
				toks = append(toks, token{kind: tCell, text: s[i:k]})
				i = k
			} else {
				toks = append(toks, token{kind: tIdent, text: strings.ToUpper(letters)})
				i = j
			}
		case strings.ContainsRune("+-*/(),:", rune(ch)):
			toks = append(toks, token{kind: tOp, text: string(ch)})
			i++
		case ch == '<' || ch == '>' || ch == '=':
			if i+1 < len(s) && (s[i+1] == '=' || (ch == '<' && s[i+1] == '>')) {
				toks = append(toks, token{kind: tOp, text: s[i : i+2]})
				i += 2
			} else {
				toks = append(toks, token{kind: tOp, text: string(ch)})
				i++
			}
		case ch == '#':
			if strings.HasPrefix(s[i:], "#REF!") {
				toks = append(toks, token{kind: tRefErr, text: "#REF!"})
				i += len("#REF!")
			} else {
				return nil, fmt.Errorf("unexpected character %q", string(ch))
			}
		default:
			return nil, fmt.Errorf("unexpected character %q", string(ch))
		}
	}
	toks = append(toks, token{kind: tEOF})
	return toks, nil
}

type parser struct {
	toks []token
	pos  int
}

func (p *parser) cur() token  { return p.toks[p.pos] }
func (p *parser) next() token { t := p.toks[p.pos]; p.pos++; return t }

func (p *parser) isOp(op string) bool {
	t := p.cur()
	return t.kind == tOp && t.text == op
}

func (p *parser) parseExpr() (node, error) { return p.parseComparison() }

func (p *parser) parseComparison() (node, error) {
	l, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	for p.cur().kind == tOp && isComparison(p.cur().text) {
		op := p.next().text
		r, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		l = binaryExpr{op: op, l: l, r: r}
	}
	return l, nil
}

func isComparison(op string) bool {
	switch op {
	case "=", "<>", "<", ">", "<=", ">=":
		return true
	}
	return false
}

func (p *parser) parseAdditive() (node, error) {
	l, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") || p.isOp("-") {
		op := p.next().text
		r, err := p.parseMultiplicative()
		if err != nil {
			return nil, err
		}
		l = binaryExpr{op: op, l: l, r: r}
	}
	return l, nil
}

func (p *parser) parseMultiplicative() (node, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.isOp("*") || p.isOp("/") {
		op := p.next().text
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l = binaryExpr{op: op, l: l, r: r}
	}
	return l, nil
}

func (p *parser) parseUnary() (node, error) {
	if p.isOp("+") || p.isOp("-") {
		op := p.next().text
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return unaryExpr{op: op, x: x}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (node, error) {
	t := p.cur()
	switch t.kind {
	case tRefErr:
		p.next()
		return refError{}, nil
	case tNumber:
		p.next()
		return numberLit{v: t.num}, nil
	case tString:
		p.next()
		return stringLit{v: t.text}, nil
	case tCell:
		p.next()
		row, col, ok := parseA1(t.text)
		if !ok {
			return nil, fmt.Errorf("invalid reference %q", t.text)
		}
		if p.isOp(":") {
			p.next()
			end := p.cur()
			if end.kind != tCell {
				return nil, fmt.Errorf("range end must be a cell reference")
			}
			p.next()
			r2, c2, ok := parseA1(end.text)
			if !ok {
				return nil, fmt.Errorf("invalid reference %q", end.text)
			}
			return rangeRef{r1: row, c1: col, r2: r2, c2: c2}, nil
		}
		return cellRef{row: row, col: col}, nil
	case tIdent:
		p.next()
		if !p.isOp("(") {
			// Bare TRUE/FALSE are boolean literals; a name followed by "(" stays a
			// function call (so TRUE() is still an unknown function, #NAME?).
			switch t.text {
			case "TRUE":
				return boolLit{v: true}, nil
			case "FALSE":
				return boolLit{v: false}, nil
			}
			return nil, fmt.Errorf("unknown name %q", t.text)
		}
		p.next()
		var args []node
		if !p.isOp(")") {
			for {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if p.isOp(",") {
					p.next()
					continue
				}
				break
			}
		}
		if !p.isOp(")") {
			return nil, fmt.Errorf("expected ) after arguments")
		}
		p.next()
		return callExpr{name: t.text, args: args}, nil
	case tOp:
		if t.text == "(" {
			p.next()
			n, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if !p.isOp(")") {
				return nil, fmt.Errorf("expected )")
			}
			p.next()
			return n, nil
		}
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}