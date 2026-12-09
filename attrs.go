package tmpl

import (
	"fmt"
	"html/template"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"text/template/parse"
	"unsafe"
)

// attrNamePattern matches the attribute names attrs accepts, including
// framework attributes such as @click, :class and x-on:click.
var attrNamePattern = regexp.MustCompile(`^[A-Za-z_:@][-A-Za-z0-9_:.@]*$`)

// attrSet holds what attrs needs for one template set: the string literals
// written in its templates, and the templates that escape attribute values,
// cached for attribute names that are literals. The literals are collected
// the first time attrs needs them, so template sets that never call attrs
// pay nothing.
type attrSet struct {
	parsed    *template.Template
	once      sync.Once
	literals  map[literal]struct{}
	templates sync.Map // map[string]*template.Template
}

// newAttrSet returns an attrSet for the template set t.
func newAttrSet(t *template.Template) *attrSet {
	return &attrSet{parsed: t}
}

// collectLiterals collects the string literals in every template of the set.
func (s *attrSet) collectLiterals() {
	s.literals = map[literal]struct{}{}
	for _, x := range s.parsed.Templates() {
		if x.Tree != nil {
			s.collect(x.Tree.Root)
		}
	}
}

// attrs renders HTML attributes from successive name and value arguments,
// in order. A true value renders the attribute name alone, and false or nil
// omits the attribute. A template.HTMLAttr in place of a name, such as the
// result of another attrs call, is added as it is, and nil is skipped.
//
// String literals in s are trusted like the rest of the template, even when
// passed through variables or props. Other values are escaped for their
// attribute as html/template escapes them, so an href is checked as a URL and
// an onclick as JavaScript.
func (s *attrSet) attrs(v ...any) (template.HTMLAttr, error) {
	var b strings.Builder
	var name string
	var hasName bool
	for _, arg := range v {
		if hasName {
			if err := s.writeAttr(&b, name, arg); err != nil {
				return "", err
			}
			hasName = false
			continue
		}
		switch arg := arg.(type) {
		case nil:
		case string:
			name, hasName = arg, true
		case template.HTMLAttr:
			if arg != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(string(arg))
			}
		default:
			return "", fmt.Errorf("expected string key found %T", arg)
		}
	}
	if hasName {
		return "", fmt.Errorf("key %v missing value", name)
	}
	return template.HTMLAttr(b.String()), nil
}

func (s *attrSet) writeAttr(b *strings.Builder, name string, value any) error {
	if _, ok := value.(template.HTMLAttr); ok {
		return fmt.Errorf("expected value for key %s found template.HTMLAttr", name)
	}
	on, isBool := toggle(value)
	if isBool && !on {
		return nil
	}
	if !attrNamePattern.MatchString(name) {
		return fmt.Errorf("invalid attribute name %q", name)
	}
	if b.Len() > 0 {
		b.WriteByte(' ')
	}
	if isBool {
		b.WriteString(name)
		return nil
	}
	if str, ok := value.(string); ok && s.isLiteral(str) {
		b.WriteString(name + `="` + template.HTMLEscapeString(str) + `"`)
		return nil
	}
	t, err := s.template(name)
	if err != nil {
		return err
	}
	var attr strings.Builder
	if err := t.Execute(&attr, value); err != nil {
		return err
	}
	b.WriteString(strings.TrimSuffix(strings.TrimPrefix(attr.String(), "<p "), ">"))
	return nil
}

// toggle reports whether value turns an attribute on or off: nil, a nil
// pointer or a bool, including named bool types and pointers to bools.
func toggle(value any) (on, ok bool) {
	switch value := value.(type) {
	case nil:
		return false, true
	case bool:
		return value, true
	}
	rv := reflect.ValueOf(value)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return false, true
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Bool {
		return rv.Bool(), true
	}
	return false, false
}

// template returns the template that escapes a value for attribute name.
// It is cached when name is a literal, so the cache is bounded by the
// templates.
func (s *attrSet) template(name string) (*template.Template, error) {
	if t, ok := s.templates.Load(name); ok {
		return t.(*template.Template), nil
	}
	t, err := template.New("").Parse(`<p ` + name + `="{{.}}">`)
	if err != nil {
		return nil, err
	}
	if s.isLiteral(name) {
		s.templates.Store(name, t)
	}
	return t, nil
}

// literal identifies a string by its memory. A string literal parsed from a
// template keeps its memory wherever it is passed, and template data never
// shares it, so a string with the same memory was written in a template.
type literal struct {
	data *byte
	len  int
}

// isLiteral reports whether str is a string literal written in a template of
// the set. A nil set has no literals.
func (s *attrSet) isLiteral(str string) bool {
	if s == nil || s.parsed == nil || str == "" {
		return false
	}
	s.once.Do(s.collectLiterals)
	_, ok := s.literals[literal{unsafe.StringData(str), len(str)}]
	return ok
}

func (s *attrSet) collect(node parse.Node) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n != nil {
			for _, c := range n.Nodes {
				s.collect(c)
			}
		}
	case *parse.ActionNode:
		s.collect(n.Pipe)
	case *parse.IfNode:
		s.collect(&n.BranchNode)
	case *parse.RangeNode:
		s.collect(&n.BranchNode)
	case *parse.WithNode:
		s.collect(&n.BranchNode)
	case *parse.BranchNode:
		s.collect(n.Pipe)
		s.collect(n.List)
		s.collect(n.ElseList)
	case *parse.TemplateNode:
		s.collect(n.Pipe)
	case *parse.ChainNode:
		s.collect(n.Node)
	case *parse.PipeNode:
		if n != nil {
			for _, c := range n.Cmds {
				s.collect(c)
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			s.collect(arg)
		}
	case *parse.StringNode:
		if n.Text != "" {
			s.literals[literal{unsafe.StringData(n.Text), len(n.Text)}] = struct{}{}
		}
	}
}
