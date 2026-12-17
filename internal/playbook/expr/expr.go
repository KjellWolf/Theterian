package expr

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Undefined marks a variable that is not set; most operations reject it.
type Undefined struct{ Name string }

const (
	nodeLiteral = iota
	nodeName
	nodeAttr
	nodeIndex
	nodeFilter
	nodeTest
	nodeBinary
	nodeNot
	nodeAnd
	nodeOr
	nodeList
)

type node struct {
	kind   int
	name   string
	op     string
	value  any
	left   *node
	right  *node
	args   []*node
	negate bool
}

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokString
	tokNumber
	tokOp
)

type token struct {
	kind tokenKind
	text string
}

var operators = []string{"==", "!=", "<=", ">=", "(", ")", "[", "]", ",", ".", "|", "<", ">", "+"}

var comparisons = map[string]bool{"==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true}

var keywords = map[string]bool{"and": true, "or": true, "not": true, "in": true, "is": true}

func lex(source string) ([]token, error) {
	var tokens []token
	for i := 0; i < len(source); {
		c := rune(source[i])
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '\'' || c == '"':
			value, next, err := readString(source, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, token{kind: tokString, text: value})
			i = next
		case unicode.IsDigit(c):
			start := i
			for i < len(source) && (unicode.IsDigit(rune(source[i])) || source[i] == '.') {
				i++
			}
			tokens = append(tokens, token{kind: tokNumber, text: source[start:i]})
		case unicode.IsLetter(c) || c == '_':
			start := i
			for i < len(source) && (unicode.IsLetter(rune(source[i])) || unicode.IsDigit(rune(source[i])) || source[i] == '_') {
				i++
			}
			tokens = append(tokens, token{kind: tokIdent, text: source[start:i]})
		default:
			op := operatorAt(source[i:])
			if op == "" {
				return nil, fmt.Errorf("unerwartetes Zeichen %q an Position %d", c, i)
			}
			tokens = append(tokens, token{kind: tokOp, text: op})
			i += len(op)
		}
	}
	return append(tokens, token{kind: tokEOF}), nil
}

func operatorAt(rest string) string {
	for _, op := range operators {
		if strings.HasPrefix(rest, op) {
			return op
		}
	}
	return ""
}

func readString(source string, start int) (string, int, error) {
	quote := source[start]
	var builder strings.Builder
	for i := start + 1; i < len(source); i++ {
		c := source[i]
		if c == '\\' && i+1 < len(source) {
			i++
			switch source[i] {
			case 'n':
				builder.WriteByte('\n')
			case 't':
				builder.WriteByte('\t')
			default:
				builder.WriteByte(source[i])
			}
			continue
		}
		if c == quote {
			return builder.String(), i + 1, nil
		}
		builder.WriteByte(c)
	}
	return "", 0, fmt.Errorf("Zeichenkette ist nicht geschlossen")
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) peek() token { return p.peekAt(0) }

func (p *parser) peekAt(offset int) token {
	if p.pos+offset < len(p.tokens) {
		return p.tokens[p.pos+offset]
	}
	return token{kind: tokEOF}
}

func (p *parser) next() token {
	current := p.peek()
	if current.kind != tokEOF {
		p.pos++
	}
	return current
}

func (p *parser) isOp(op string) bool {
	current := p.peek()
	return current.kind == tokOp && current.text == op
}

func (p *parser) isKeyword(word string) bool {
	current := p.peek()
	return current.kind == tokIdent && current.text == word
}

func (p *parser) expectOp(op string) error {
	if !p.isOp(op) {
		return fmt.Errorf("%q erwartet", op)
	}
	p.next()
	return nil
}

func parseExpression(source string) (*node, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return nil, fmt.Errorf("leerer Ausdruck")
	}
	tokens, err := lex(trimmed)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	result, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unerwartetes Token %q", p.peek().text)
	}
	return result, nil
}

func (p *parser) parseOr() (*node, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.isKeyword("or") {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &node{kind: nodeOr, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (*node, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.isKeyword("and") {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &node{kind: nodeAnd, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseNot() (*node, error) {
	if p.isKeyword("not") {
		p.next()
		operand, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &node{kind: nodeNot, left: operand}, nil
	}
	return p.parseCompare()
}

func (p *parser) parseCompare() (*node, error) {
	left, err := p.parseSum()
	if err != nil {
		return nil, err
	}
	for {
		current := p.peek()
		switch {
		case current.kind == tokOp && comparisons[current.text]:
			p.next()
			right, err := p.parseSum()
			if err != nil {
				return nil, err
			}
			left = &node{kind: nodeBinary, op: current.text, left: left, right: right}
		case p.isKeyword("in"):
			p.next()
			right, err := p.parseSum()
			if err != nil {
				return nil, err
			}
			left = &node{kind: nodeBinary, op: "in", left: left, right: right}
		case p.isKeyword("not") && p.peekAt(1).kind == tokIdent && p.peekAt(1).text == "in":
			p.next()
			p.next()
			right, err := p.parseSum()
			if err != nil {
				return nil, err
			}
			left = &node{kind: nodeBinary, op: "not in", left: left, right: right}
		case p.isKeyword("is"):
			p.next()
			negate := false
			if p.isKeyword("not") {
				p.next()
				negate = true
			}
			name := p.next()
			if name.kind != tokIdent {
				return nil, fmt.Errorf("Testname nach 'is' erwartet")
			}
			left = &node{kind: nodeTest, name: name.text, left: left, negate: negate}
		default:
			return left, nil
		}
	}
}

func (p *parser) parseSum() (*node, error) {
	left, err := p.parseFilter()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") {
		p.next()
		right, err := p.parseFilter()
		if err != nil {
			return nil, err
		}
		left = &node{kind: nodeBinary, op: "+", left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseFilter() (*node, error) {
	left, err := p.parsePostfix()
	if err != nil {
		return nil, err
	}
	for p.isOp("|") {
		p.next()
		name := p.next()
		if name.kind != tokIdent {
			return nil, fmt.Errorf("Filtername erwartet")
		}
		filter := &node{kind: nodeFilter, name: name.text, left: left}
		if p.isOp("(") {
			args, err := p.parseArgs()
			if err != nil {
				return nil, err
			}
			filter.args = args
		}
		left = filter
	}
	return left, nil
}

func (p *parser) parseArgs() ([]*node, error) {
	if err := p.expectOp("("); err != nil {
		return nil, err
	}
	var args []*node
	for !p.isOp(")") {
		arg, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if !p.isOp(",") {
			break
		}
		p.next()
	}
	return args, p.expectOp(")")
}

func (p *parser) parsePostfix() (*node, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.isOp("."):
			p.next()
			name := p.next()
			if name.kind != tokIdent {
				return nil, fmt.Errorf("Attributname nach '.' erwartet")
			}
			left = &node{kind: nodeAttr, name: name.text, left: left}
		case p.isOp("["):
			p.next()
			key, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			left = &node{kind: nodeIndex, left: left, right: key}
		default:
			return left, nil
		}
	}
}

func (p *parser) parsePrimary() (*node, error) {
	current := p.next()
	switch current.kind {
	case tokString:
		return &node{kind: nodeLiteral, value: current.text}, nil
	case tokNumber:
		if strings.Contains(current.text, ".") {
			number, err := strconv.ParseFloat(current.text, 64)
			if err != nil {
				return nil, err
			}
			return &node{kind: nodeLiteral, value: number}, nil
		}
		number, err := strconv.Atoi(current.text)
		if err != nil {
			return nil, err
		}
		return &node{kind: nodeLiteral, value: number}, nil
	case tokIdent:
		switch current.text {
		case "true", "True":
			return &node{kind: nodeLiteral, value: true}, nil
		case "false", "False":
			return &node{kind: nodeLiteral, value: false}, nil
		case "none", "None":
			return &node{kind: nodeLiteral}, nil
		}
		if keywords[current.text] {
			return nil, fmt.Errorf("Schlüsselwort %q an unerwarteter Stelle", current.text)
		}
		return &node{kind: nodeName, name: current.text}, nil
	case tokOp:
		switch current.text {
		case "(":
			inner, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			return inner, p.expectOp(")")
		case "[":
			list := &node{kind: nodeList}
			for !p.isOp("]") {
				item, err := p.parseOr()
				if err != nil {
					return nil, err
				}
				list.args = append(list.args, item)
				if !p.isOp(",") {
					break
				}
				p.next()
			}
			return list, p.expectOp("]")
		}
	case tokEOF:
		return nil, fmt.Errorf("Ausdruck endet unerwartet")
	}
	return nil, fmt.Errorf("unerwartetes Token %q", current.text)
}

func evaluate(n *node, vars map[string]any) (any, error) {
	switch n.kind {
	case nodeLiteral:
		return n.value, nil
	case nodeName:
		if value, ok := vars[n.name]; ok {
			return value, nil
		}
		return Undefined{Name: n.name}, nil
	case nodeAttr, nodeIndex:
		base, err := operand(n.left, vars)
		if err != nil {
			return nil, err
		}
		var key any = n.name
		if n.kind == nodeIndex {
			if key, err = operand(n.right, vars); err != nil {
				return nil, err
			}
		}
		return index(base, key)
	case nodeFilter:
		base, err := evaluate(n.left, vars)
		if err != nil {
			return nil, err
		}
		args := make([]any, 0, len(n.args))
		for _, arg := range n.args {
			value, err := operand(arg, vars)
			if err != nil {
				return nil, err
			}
			args = append(args, value)
		}
		return applyFilter(n.name, base, args)
	case nodeTest:
		value, err := evaluate(n.left, vars)
		if err != nil {
			return nil, err
		}
		result, err := runTest(n.name, value)
		if err != nil {
			return nil, err
		}
		return result != n.negate, nil
	case nodeBinary:
		left, err := operand(n.left, vars)
		if err != nil {
			return nil, err
		}
		right, err := operand(n.right, vars)
		if err != nil {
			return nil, err
		}
		return binary(n.op, left, right)
	case nodeNot:
		value, err := operand(n.left, vars)
		if err != nil {
			return nil, err
		}
		return !truthy(value), nil
	case nodeAnd, nodeOr:
		left, err := operand(n.left, vars)
		if err != nil {
			return nil, err
		}
		if (n.kind == nodeAnd) != truthy(left) {
			return truthy(left), nil
		}
		right, err := operand(n.right, vars)
		if err != nil {
			return nil, err
		}
		return truthy(right), nil
	case nodeList:
		items := make([]any, 0, len(n.args))
		for _, arg := range n.args {
			value, err := operand(arg, vars)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		return items, nil
	}
	return nil, fmt.Errorf("unbekannter Ausdrucksknoten")
}

// operand evaluates a node and rejects undefined values.
func operand(n *node, vars map[string]any) (any, error) {
	value, err := evaluate(n, vars)
	if err != nil {
		return nil, err
	}
	if undefined, ok := value.(Undefined); ok {
		return nil, fmt.Errorf("Variable %q ist nicht definiert", undefined.Name)
	}
	return value, nil
}

func index(base any, key any) (any, error) {
	switch container := base.(type) {
	case map[string]any:
		name := fmt.Sprint(key)
		if value, ok := container[name]; ok {
			return value, nil
		}
		return Undefined{Name: name}, nil
	case []any:
		position, ok := key.(int)
		if !ok || position < 0 || position >= len(container) {
			return nil, fmt.Errorf("Listenindex %v ist ungültig", key)
		}
		return container[position], nil
	}
	return nil, fmt.Errorf("Wert vom Typ %T unterstützt keinen Zugriff auf %v", base, key)
}

func runTest(name string, value any) (bool, error) {
	_, undefined := value.(Undefined)
	switch name {
	case "defined":
		return !undefined, nil
	case "undefined":
		return undefined, nil
	}
	if undefined {
		return false, nil
	}
	switch name {
	case "none":
		return value == nil, nil
	case "string":
		_, ok := value.(string)
		return ok, nil
	case "number":
		_, ok := toFloat(value)
		return ok, nil
	case "true":
		return value == true, nil
	case "false":
		return value == false, nil
	case "mapping":
		_, ok := value.(map[string]any)
		return ok, nil
	case "sequence":
		_, ok := value.([]any)
		return ok, nil
	case "changed", "failed", "skipped", "succeeded", "success":
		result, ok := value.(map[string]any)
		if !ok {
			return false, nil
		}
		switch name {
		case "changed":
			return flag(result, "changed"), nil
		case "failed":
			return flag(result, "failed"), nil
		case "skipped":
			return flag(result, "skipped"), nil
		}
		return !flag(result, "failed"), nil
	}
	return false, fmt.Errorf("Test %q wird nicht unterstützt", name)
}

func flag(values map[string]any, key string) bool {
	value, _ := values[key].(bool)
	return value
}

func binary(op string, left, right any) (any, error) {
	switch op {
	case "==":
		return equal(left, right), nil
	case "!=":
		return !equal(left, right), nil
	case "<", "<=", ">", ">=":
		return order(op, left, right)
	case "in":
		return contains(right, left)
	case "not in":
		found, err := contains(right, left)
		return !found, err
	case "+":
		return add(left, right)
	}
	return nil, fmt.Errorf("Operator %q wird nicht unterstützt", op)
}

func equal(left, right any) bool {
	if l, ok := toFloat(left); ok {
		r, ok := toFloat(right)
		return ok && l == r
	}
	return reflect.DeepEqual(left, right)
}

func order(op string, left, right any) (bool, error) {
	cmp := 0
	if l, ok := toFloat(left); ok {
		r, ok := toFloat(right)
		if !ok {
			return false, fmt.Errorf("Vergleich einer Zahl mit %T ist nicht möglich", right)
		}
		switch {
		case l < r:
			cmp = -1
		case l > r:
			cmp = 1
		}
	} else if l, ok := left.(string); ok {
		r, ok := right.(string)
		if !ok {
			return false, fmt.Errorf("Vergleich einer Zeichenkette mit %T ist nicht möglich", right)
		}
		cmp = strings.Compare(l, r)
	} else {
		return false, fmt.Errorf("Vergleich für %T wird nicht unterstützt", left)
	}
	switch op {
	case "<":
		return cmp < 0, nil
	case "<=":
		return cmp <= 0, nil
	case ">":
		return cmp > 0, nil
	}
	return cmp >= 0, nil
}

func contains(container, item any) (bool, error) {
	switch typed := container.(type) {
	case []any:
		for _, value := range typed {
			if equal(value, item) {
				return true, nil
			}
		}
		return false, nil
	case map[string]any:
		_, ok := typed[fmt.Sprint(item)]
		return ok, nil
	case string:
		return strings.Contains(typed, fmt.Sprint(item)), nil
	}
	return false, fmt.Errorf("'in' ist für %T nicht möglich", container)
}

func add(left, right any) (any, error) {
	switch l := left.(type) {
	case string:
		if r, ok := right.(string); ok {
			return l + r, nil
		}
	case []any:
		if r, ok := right.([]any); ok {
			return append(append([]any{}, l...), r...), nil
		}
	case int:
		if r, ok := right.(int); ok {
			return l + r, nil
		}
	}
	l, lok := toFloat(left)
	r, rok := toFloat(right)
	if lok && rok {
		return l + r, nil
	}
	return nil, fmt.Errorf("Addition von %T und %T ist nicht möglich", left, right)
}

func applyFilter(name string, value any, args []any) (any, error) {
	undefined, isUndefined := value.(Undefined)
	if isUndefined && name != "default" && name != "d" && name != "mandatory" {
		return nil, fmt.Errorf("Variable %q ist nicht definiert", undefined.Name)
	}
	switch name {
	case "default", "d":
		useDefault := isUndefined || (len(args) > 1 && truthy(args[1]) && !truthy(value))
		if !useDefault {
			return value, nil
		}
		if len(args) > 0 {
			return args[0], nil
		}
		return "", nil
	case "mandatory":
		if isUndefined {
			return nil, fmt.Errorf("Pflichtwert %q fehlt", undefined.Name)
		}
		return value, nil
	case "lower":
		return strings.ToLower(text(value)), nil
	case "upper":
		return strings.ToUpper(text(value)), nil
	case "trim":
		return strings.TrimSpace(text(value)), nil
	case "string":
		return text(value), nil
	case "int":
		if number, ok := toFloat(value); ok {
			return int(number), nil
		}
		return strconv.Atoi(strings.TrimSpace(text(value)))
	case "bool":
		if s, ok := value.(string); ok {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "true", "yes", "on", "1", "y":
				return true, nil
			}
			return false, nil
		}
		return truthy(value), nil
	case "length", "count":
		switch typed := value.(type) {
		case []any:
			return len(typed), nil
		case map[string]any:
			return len(typed), nil
		case string:
			return utf8.RuneCountInString(typed), nil
		}
		return nil, fmt.Errorf("length ist für %T nicht möglich", value)
	case "join":
		items, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("join erwartet eine Liste")
		}
		separator := ""
		if len(args) > 0 {
			separator = text(args[0])
		}
		parts := make([]string, 0, len(items))
		for _, item := range items {
			parts = append(parts, text(item))
		}
		return strings.Join(parts, separator), nil
	case "first", "last":
		items, ok := value.([]any)
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("%s erwartet eine nicht leere Liste", name)
		}
		if name == "first" {
			return items[0], nil
		}
		return items[len(items)-1], nil
	case "basename":
		return path.Base(text(value)), nil
	case "dirname":
		return path.Dir(text(value)), nil
	case "b64encode":
		return base64.StdEncoding.EncodeToString([]byte(text(value))), nil
	case "b64decode":
		decoded, err := base64.StdEncoding.DecodeString(text(value))
		return string(decoded), err
	case "replace":
		if len(args) != 2 {
			return nil, fmt.Errorf("replace erwartet zwei Argumente")
		}
		return strings.ReplaceAll(text(value), text(args[0]), text(args[1])), nil
	case "split":
		separator := " "
		if len(args) > 0 {
			separator = text(args[0])
		}
		parts := strings.Split(text(value), separator)
		result := make([]any, 0, len(parts))
		for _, part := range parts {
			result = append(result, part)
		}
		return result, nil
	case "to_json":
		encoded, err := json.Marshal(value)
		return string(encoded), err
	}
	return nil, fmt.Errorf("Filter %q wird nicht unterstützt", name)
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	}
	number, ok := toFloat(value)
	return ok && number != 0
}

func toFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, true
	}
	return 0, false
}

func text(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				parts = append(parts, "'"+s+"'")
				continue
			}
			parts = append(parts, text(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprint(value)
}

// Evaluate evaluates a single expression; a surrounding {{ }} pair is accepted.
func Evaluate(source string, vars map[string]any) (any, error) {
	n, err := parseExpression(unwrap(source))
	if err != nil {
		return nil, err
	}
	return operand(n, vars)
}

// Condition evaluates an expression and returns its truth value.
func Condition(source string, vars map[string]any) (bool, error) {
	value, err := Evaluate(source, vars)
	if err != nil {
		return false, err
	}
	return truthy(value), nil
}

// CheckExpression validates expression syntax without evaluating it.
func CheckExpression(source string) error {
	_, err := parseExpression(unwrap(source))
	return err
}

// Render resolves {{ }} placeholders; a single placeholder keeps its native type.
func Render(source string, vars map[string]any) (any, error) {
	if !strings.Contains(source, "{{") {
		return source, nil
	}
	parts, err := segments(source)
	if err != nil {
		return nil, err
	}
	if len(parts) == 1 && parts[0].isExpression {
		return Evaluate(parts[0].text, vars)
	}
	var builder strings.Builder
	for _, part := range parts {
		if !part.isExpression {
			builder.WriteString(part.text)
			continue
		}
		value, err := Evaluate(part.text, vars)
		if err != nil {
			return nil, err
		}
		builder.WriteString(text(value))
	}
	return builder.String(), nil
}

// CheckTemplate validates {{ }} placeholders without evaluating them.
func CheckTemplate(source string) error {
	if !strings.Contains(source, "{{") && !strings.Contains(source, "{%") {
		return nil
	}
	parts, err := segments(source)
	if err != nil {
		return err
	}
	for _, part := range parts {
		if part.isExpression {
			if err := CheckExpression(part.text); err != nil {
				return fmt.Errorf("Ausdruck %q ungültig: %w", part.text, err)
			}
		}
	}
	return nil
}

type segment struct {
	text         string
	isExpression bool
}

func segments(source string) ([]segment, error) {
	if strings.Contains(source, "{%") {
		return nil, fmt.Errorf("Jinja-Blöcke {%% %%} werden nicht unterstützt")
	}
	var result []segment
	rest := source
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			break
		}
		if start > 0 {
			result = append(result, segment{text: rest[:start]})
		}
		end := strings.Index(rest[start+2:], "}}")
		if end < 0 {
			return nil, fmt.Errorf("Platzhalter {{ ist nicht geschlossen")
		}
		result = append(result, segment{text: strings.TrimSpace(rest[start+2 : start+2+end]), isExpression: true})
		rest = rest[start+2+end+2:]
	}
	if rest != "" {
		result = append(result, segment{text: rest})
	}
	return result, nil
}

func unwrap(source string) string {
	trimmed := strings.TrimSpace(source)
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") && strings.Count(trimmed, "{{") == 1 && strings.Count(trimmed, "}}") == 1 {
		return strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	}
	return trimmed
}
