package apksim

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
)

// uiSelector is a parsed `new UiSelector().a(..).b(..)` chain, the query
// language the uiautomator2 driver speaks. It is evaluated over the page
// source the dump converts to, with UiSelector's semantics: every method is a
// filter, strings match whole, *Matches is a whole Java regex match.
type uiSelector struct {
	preds    []func(*uia2driver.ParsedElement) bool
	instance int // instance(n): the nth match, 0-based
}

// selectorCall is one `.name(arg)` in the chain.
type selectorCall struct {
	name string
	arg  string // string arguments unescaped; booleans and ints as written
	str  bool   // the argument was a string literal
}

// parseUiSelector parses a UiSelector chain as the uiautomator2 driver writes
// it. Unknown methods and malformed chains are errors, so a query this
// interpreter does not understand fails instead of matching the wrong element.
func parseUiSelector(src string) (*uiSelector, error) {
	s := strings.TrimSpace(src)
	const prefix = "new UiSelector()"
	if !strings.HasPrefix(s, prefix) {
		return nil, fmt.Errorf("apksim: unsupported UiSelector %q", src)
	}
	calls, err := splitCalls(s[len(prefix):])
	if err != nil {
		return nil, fmt.Errorf("apksim: UiSelector %q: %w", src, err)
	}
	sel := &uiSelector{}
	for _, c := range calls {
		if err := sel.add(c); err != nil {
			return nil, fmt.Errorf("apksim: UiSelector %q: %w", src, err)
		}
	}
	return sel, nil
}

// splitCalls splits `.a("x").b(true)` into calls. String arguments may hold
// any character; only `\"` is an escape (core.EscapeUiSelectorString), so
// other backslashes reach the regex engine unchanged.
func splitCalls(s string) ([]selectorCall, error) {
	var calls []selectorCall
	i := 0
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\n' || s[i] == '\t' {
			i++
			continue
		}
		if s[i] != '.' {
			return nil, fmt.Errorf("expected '.' at %d", i)
		}
		i++
		open := strings.IndexByte(s[i:], '(')
		if open < 0 {
			return nil, fmt.Errorf("missing '(' after %q", s[i:])
		}
		name := s[i : i+open]
		i += open + 1
		c := selectorCall{name: name}
		if i < len(s) && s[i] == '"' {
			c.str = true
			var b strings.Builder
			i++
			closed := false
			for i < len(s) {
				ch := s[i]
				if ch == '\\' && i+1 < len(s) && s[i+1] == '"' {
					b.WriteByte('"')
					i += 2
					continue
				}
				if ch == '"' {
					closed = true
					i++
					break
				}
				b.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string in %s()", name)
			}
			c.arg = b.String()
			if i >= len(s) || s[i] != ')' {
				return nil, fmt.Errorf("expected ')' after %s(\"...\"", name)
			}
			i++
		} else {
			end := strings.IndexByte(s[i:], ')')
			if end < 0 {
				return nil, fmt.Errorf("missing ')' in %s(", name)
			}
			c.arg = strings.TrimSpace(s[i : i+end])
			i += end + 1
		}
		calls = append(calls, c)
	}
	return calls, nil
}

// javaFullMatch compiles a Java regex for a whole-string match
// (Pattern.matches). Java-only constructs Go's RE2 lacks (lookaround,
// backreferences, possessive quantifiers) are an error.
func javaFullMatch(re string) (*regexp.Regexp, error) {
	r, err := regexp.Compile(`\A(?:` + re + `)\z`)
	if err != nil {
		return nil, fmt.Errorf("regex %q is not supported on apksim: %w", re, err)
	}
	return r, nil
}

func (s *uiSelector) add(c selectorCall) error {
	strField := func(get func(*uia2driver.ParsedElement) string) (func(*uia2driver.ParsedElement) bool, error) {
		if !c.str {
			return nil, fmt.Errorf("%s() wants a string", c.name)
		}
		want := c.arg
		switch {
		case strings.HasSuffix(c.name, "Matches"):
			re, err := javaFullMatch(want)
			if err != nil {
				return nil, err
			}
			return func(e *uia2driver.ParsedElement) bool { return re.MatchString(get(e)) }, nil
		case strings.HasSuffix(c.name, "Contains"):
			return func(e *uia2driver.ParsedElement) bool { return strings.Contains(get(e), want) }, nil
		case strings.HasSuffix(c.name, "StartsWith"):
			return func(e *uia2driver.ParsedElement) bool { return strings.HasPrefix(get(e), want) }, nil
		default:
			return func(e *uia2driver.ParsedElement) bool { return get(e) == want }, nil
		}
	}
	boolField := func(get func(*uia2driver.ParsedElement) bool) (func(*uia2driver.ParsedElement) bool, error) {
		want, err := strconv.ParseBool(c.arg)
		if err != nil || c.str {
			return nil, fmt.Errorf("%s() wants true or false", c.name)
		}
		return func(e *uia2driver.ParsedElement) bool { return get(e) == want }, nil
	}

	var pred func(*uia2driver.ParsedElement) bool
	var err error
	switch c.name {
	case "text", "textMatches", "textContains", "textStartsWith":
		pred, err = strField(func(e *uia2driver.ParsedElement) string { return e.Text })
	case "description", "descriptionMatches", "descriptionContains", "descriptionStartsWith":
		pred, err = strField(func(e *uia2driver.ParsedElement) string { return e.ContentDesc })
	case "hint", "hintMatches", "hintContains", "hintStartsWith":
		pred, err = strField(func(e *uia2driver.ParsedElement) string { return e.HintText })
	case "resourceId", "resourceIdMatches":
		pred, err = strField(func(e *uia2driver.ParsedElement) string { return e.ResourceID })
	case "className", "classNameMatches":
		pred, err = strField(func(e *uia2driver.ParsedElement) string { return e.ClassName })
	case "clickable":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Clickable })
	case "enabled":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Enabled })
	case "selected":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Selected })
	case "checked":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Checked })
	case "focused":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Focused })
	case "scrollable":
		pred, err = boolField(func(e *uia2driver.ParsedElement) bool { return e.Scrollable })
	case "instance":
		n, perr := strconv.Atoi(c.arg)
		if perr != nil || n < 0 {
			return fmt.Errorf("instance() wants a non-negative int")
		}
		s.instance = n
		return nil
	default:
		return fmt.Errorf("%s() is not supported on apksim", c.name)
	}
	if err != nil {
		return err
	}
	s.preds = append(s.preds, pred)
	return nil
}

func (s *uiSelector) matches(e *uia2driver.ParsedElement) bool {
	for _, p := range s.preds {
		if !p(e) {
			return false
		}
	}
	return true
}

// find returns the instance-th element matching, in document order.
func (s *uiSelector) find(elems []*uia2driver.ParsedElement) *uia2driver.ParsedElement {
	n := 0
	for _, e := range elems {
		if s.matches(e) {
			if n == s.instance {
				return e
			}
			n++
		}
	}
	return nil
}
