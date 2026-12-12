// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"bytes"
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// sourceFile is a parsed Terraform file. Its text leaves it only through clean,
// which takes the secrets out.
type sourceFile struct {
	text     []byte
	blocks   []*hclsyntax.Block // those that end before the first error
	dropped  int                // line from which blocks are left out; 0 for none
	errors   []*hcl.Diagnostic
	warnings []*hcl.Diagnostic
	comments []hcl.Range
	edits    []edit // in the order of the text; none overlaps another
}

// edit replaces a piece of the source text.
type edit struct {
	start, end int
	text       string
	whole      bool // the value of a setting as a whole
}

// parseSource reads a file with the HCL parser. After an error the parser only
// guesses where blocks end, so the blocks from there on are left out.
func parseSource(text []byte, path string) *sourceFile {
	f := &sourceFile{text: text}
	file, diagnostics := hclsyntax.ParseConfig(text, path, hcl.InitialPos)
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity != hcl.DiagError {
			f.warnings = append(f.warnings, diagnostic)
			continue
		}
		f.errors = append(f.errors, diagnostic)
		line := 1
		if diagnostic.Subject != nil {
			line = diagnostic.Subject.Start.Line
		}
		if f.dropped == 0 || line < f.dropped {
			f.dropped = line
		}
	}
	if file != nil {
		if body, ok := file.Body.(*hclsyntax.Body); ok {
			for _, b := range body.Blocks {
				if f.dropped == 0 || b.CloseBraceRange.End.Line < f.dropped {
					f.blocks = append(f.blocks, b)
				}
			}
		}
	}
	f.findSecrets(path)
	return f
}

// problem describes the errors of the file in one line.
func (f *sourceFile) problem() error {
	if len(f.errors) == 0 {
		return nil
	}
	first := f.errors[0]
	text := strings.TrimSuffix(first.Summary+": "+first.Detail, ".")
	if first.Summary == "Unclosed configuration block" {
		return fmt.Errorf("the block that starts at line %d has no end; nothing from there on was read", f.dropped)
	}
	return fmt.Errorf("line %d: %s; nothing from there on was read", f.dropped, strings.Join(strings.Fields(text), " "))
}

// findSecrets notes what clean must replace: the secret values, found in the
// parsed code, and the secrets in comments and in the text of other values.
func (f *sourceFile) findSecrets(path string) {
	for _, b := range f.blocks {
		f.blockSecrets(b)
	}
	tokens, _ := hclsyntax.LexConfig(f.text, path, hcl.InitialPos)
	depth, start := 0, 0
	for _, token := range tokens {
		switch token.Type {
		case hclsyntax.TokenComment:
			f.comments = append(f.comments, token.Range)
			f.cleanText(token.Range.Start.Byte, token.Range.End.Byte)
		case hclsyntax.TokenOQuote, hclsyntax.TokenOHeredoc:
			if depth == 0 {
				start = token.Range.End.Byte
			}
			depth++
		case hclsyntax.TokenCQuote, hclsyntax.TokenCHeredoc:
			depth--
			if depth == 0 {
				f.cleanText(start, token.Range.Start.Byte)
			}
		}
	}
	// An edit inside another one is not needed.
	slices.SortStableFunc(f.edits, func(a, b edit) int { return cmp.Or(a.start-b.start, b.end-a.end) })
	kept := f.edits[:0]
	for _, e := range f.edits {
		if len(kept) == 0 || e.start >= kept[len(kept)-1].end {
			kept = append(kept, e)
		}
	}
	f.edits = kept
}

// cleanText looks for secrets by their form, as in a script.
func (f *sourceFile) cleanText(start, end int) {
	text := string(f.text[start:end])
	before, after := "", ""
	for _, marker := range []string{"#", "//", "/*"} {
		if strings.HasPrefix(text, marker) {
			before = marker
		}
	}
	if before == "/*" {
		after = "*/"
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(text, before), after)
	if cleaned := before + redactInPlace(inner) + after; cleaned != text {
		f.edits = append(f.edits, edit{start: start, end: end, text: cleaned})
	}
}

// remove replaces the value of a setting. The text keeps its lines.
func (f *sourceFile) remove(expr hclsyntax.Expression) {
	where := expr.Range()
	old := f.text[where.Start.Byte:where.End.Byte]
	text := redacted
	if _, quoted := expr.(*hclsyntax.TemplateExpr); quoted && bytes.HasPrefix(old, []byte(`"`)) {
		text = `"` + redacted + `"`
	}
	text += strings.Repeat("\n", bytes.Count(old, []byte("\n")))
	f.edits = append(f.edits, edit{start: where.Start.Byte, end: where.End.Byte, text: text, whole: true})
}

// removed reports whether the whole value is a secret.
func (f *sourceFile) removed(where hcl.Range) bool {
	return slices.ContainsFunc(f.edits, func(e edit) bool {
		return e.whole && e.start <= where.Start.Byte && where.End.Byte <= e.end
	})
}

// removedIn reports whether a value inside this place is taken out as a whole.
func (f *sourceFile) removedIn(where hcl.Range) bool {
	return slices.ContainsFunc(f.edits, func(e edit) bool {
		return e.whole && where.Start.Byte <= e.start && e.end <= where.End.Byte
	})
}

// clean is the source text between two places, without its secrets.
func (f *sourceFile) clean(start, end int) string {
	var out strings.Builder
	for _, e := range f.edits {
		if e.end <= start {
			continue
		}
		if e.start >= end {
			break
		}
		if e.start < start || e.end > end {
			// Only a part of the replaced text is asked for. It is replaced
			// line by line, so the lines can be counted.
			piece := e
			lines := strings.Split(e.text, "\n")
			first := bytes.Count(f.text[e.start:max(start, e.start)], []byte("\n"))
			last := first + bytes.Count(f.text[max(start, e.start):min(end, e.end)], []byte("\n"))
			piece.text = strings.Join(lines[min(first, len(lines)-1):min(last+1, len(lines))], "\n")
			e = piece
		}
		if e.start > start {
			out.Write(f.text[start:e.start])
		}
		out.WriteString(e.text)
		start = min(e.end, end)
	}
	if start < end {
		out.Write(f.text[start:end])
	}
	return out.String()
}

func (f *sourceFile) blockSecrets(b *hclsyntax.Block) {
	name := ""
	switch {
	case b.Type == "variable" && len(b.Labels) > 0:
		name = b.Labels[0]
		if sensitive := b.Body.Attributes["sensitive"]; sensitive != nil {
			if value, _ := sensitive.Expr.Value(nil); value.IsWhollyKnown() && goValue(value) == true {
				name = "password" // whatever it is called
			}
		}
		if given := b.Body.Attributes["default"]; given != nil && secretName(name) {
			f.secretValue(name, given.Expr)
		}
	case b.Type == "output" && len(b.Labels) > 0:
		if name = b.Labels[0]; b.Body.Attributes["value"] != nil && secretName(name) {
			f.secretValue(name, b.Body.Attributes["value"].Expr)
		}
	}
	if b.Type == "resource" && len(b.Labels) > 0 {
		encrypted := false
		if kind := b.Body.Attributes["type"]; kind != nil && b.Labels[0] == "aws_ssm_parameter" {
			text, _ := literal(kind.Expr)
			encrypted = text == "SecureString"
		}
		for _, payload := range secretPayloads {
			if given := b.Body.Attributes[payload]; given != nil && (encrypted || secretResource.MatchString(b.Labels[0])) {
				f.secretValue("password", given.Expr)
			}
		}
	}
	f.bodySecrets(b.Body)
}

// A resource that stores a secret has it in one of these settings.
var (
	secretResource = regexp.MustCompile(`_secret(_v1|_version)?$`)
	secretPayloads = []string{"value", "plaintext_value", "data", "data_json", "string_data", "binary_data"}
)

func (f *sourceFile) bodySecrets(body *hclsyntax.Body) {
	named := map[string]hclsyntax.Expression{}
	for name, attribute := range body.Attributes {
		named[name] = attribute.Expr
		if secretName(name) {
			f.secretValue(name, attribute.Expr)
		}
		// A secret may be inside, as in jsonencode({ password = "x" }).
		_ = hclsyntax.VisitAll(attribute.Expr, func(node hclsyntax.Node) hcl.Diagnostics {
			if object, ok := node.(*hclsyntax.ObjectConsExpr); ok {
				f.objectSecrets(object)
			}
			return nil
		})
	}
	f.pairSecrets(named)
	for _, nested := range body.Blocks {
		f.bodySecrets(nested.Body)
	}
}

func (f *sourceFile) objectSecrets(object *hclsyntax.ObjectConsExpr) {
	named := map[string]hclsyntax.Expression{}
	for _, item := range object.Items {
		key := f.key(item)
		named[key] = item.ValueExpr
		if secretName(key) {
			f.secretValue(key, item.ValueExpr)
		}
	}
	f.pairSecrets(named)
}

// pairSecrets handles a setting that is given as a name and a value.
func (f *sourceFile) pairSecrets(named map[string]hclsyntax.Expression) {
	for _, key := range pairKeys {
		if about, value := named[key], named["value"]; about != nil && value != nil {
			if name, ok := literal(about); ok && secretName(name) {
				f.secretValue(name, value)
			}
		}
	}
}

func (f *sourceFile) key(item hclsyntax.ObjectConsItem) string {
	return strings.Trim(string(item.KeyExpr.Range().SliceBytes(f.text)), `"`)
}

// secretValue takes out the value of a setting that holds a secret. A
// reference to the secret stays, and so do the parts of an object that only
// say which secret is meant.
func (f *sourceFile) secretValue(name string, expr hclsyntax.Expression) {
	switch typed := expr.(type) {
	case *hclsyntax.ObjectConsExpr:
		for _, item := range typed.Items {
			if key := f.key(item); !aboutSecret(key) {
				f.secretValue(name+"_"+key, item.ValueExpr)
			}
		}
		return
	case *hclsyntax.TupleConsExpr:
		if slices.ContainsFunc(typed.Exprs, func(item hclsyntax.Expression) bool { _, ok := item.(*hclsyntax.ObjectConsExpr); return ok }) {
			for _, item := range typed.Exprs {
				f.secretValue(name, item)
			}
			return
		}
	}
	if f.holdsSecret(name, expr) {
		f.remove(expr)
	}
}

// literal returns the text of an expression that is one quoted text.
func literal(expr hclsyntax.Expression) (string, bool) {
	switch expr.(type) {
	case *hclsyntax.TemplateExpr, *hclsyntax.LiteralValueExpr:
		value, diagnostics := expr.Value(nil)
		if !diagnostics.HasErrors() && value.IsWhollyKnown() && !value.IsNull() {
			return fmt.Sprint(goValue(value)), true
		}
	}
	return "", false
}

// secretArguments are the arguments of functions whose text can be in the
// result. All arguments of any other function count.
var secretArguments = map[string][]int{
	"file": {}, "filebase64": {}, "templatefile": {1}, "fileexists": {}, "pathexpand": {}, "abspath": {},
	"lookup": {0, 2}, "join": {1}, "split": {1}, "replace": {0, 2}, "regex": {1}, "regexall": {1}, "substr": {0},
	"trim": {0}, "trimprefix": {0}, "trimsuffix": {0}, "formatdate": {}, "timestamp": {}, "length": {}, "contains": {},
}

var formatVerb = regexp.MustCompile(`%[-+ #0-9.\[\]*]*[a-zA-Z]`)

// holdsSecret reports whether an expression has a text or a number of its own
// that can be a secret, next to what it refers to.
func (f *sourceFile) holdsSecret(name string, expr hclsyntax.Expression) bool {
	in := func(list ...hclsyntax.Expression) bool {
		return slices.ContainsFunc(list, func(e hclsyntax.Expression) bool { return f.holdsSecret(name, e) })
	}
	switch typed := expr.(type) {
	case *hclsyntax.LiteralValueExpr:
		text, ok := literal(typed)
		return ok && !harmless(name, text, false)
	case *hclsyntax.TemplateExpr:
		if text, ok := literal(typed); ok {
			return !harmless(name, text, true)
		}
		for i, part := range typed.Parts {
			text, ok := literal(part)
			if !ok {
				if in(part) {
					return true
				}
				continue
			}
			if i == 0 && strings.HasPrefix(text, "arn:") {
				return false
			}
			if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
				return true
			}
		}
		return false
	case *hclsyntax.TemplateWrapExpr:
		return in(typed.Wrapped)
	case *hclsyntax.ParenthesesExpr:
		return in(typed.Expression)
	case *hclsyntax.ConditionalExpr:
		return in(typed.TrueResult, typed.FalseResult)
	case *hclsyntax.IndexExpr:
		return in(typed.Collection)
	case *hclsyntax.SplatExpr:
		return in(typed.Source)
	case *hclsyntax.RelativeTraversalExpr:
		return in(typed.Source)
	case *hclsyntax.TupleConsExpr:
		return in(typed.Exprs...)
	case *hclsyntax.ObjectConsExpr:
		return slices.ContainsFunc(typed.Items, func(item hclsyntax.ObjectConsItem) bool {
			return !aboutSecret(f.key(item)) && in(item.ValueExpr)
		})
	case *hclsyntax.ForExpr:
		return in(typed.ValExpr, typed.CollExpr)
	case *hclsyntax.FunctionCallExpr:
		if typed.Name == "format" && len(typed.Args) > 0 {
			text, ok := literal(typed.Args[0])
			return ok && !harmless(name, strings.Trim(formatVerb.ReplaceAllString(text, ""), " -_:/@.,"), true) || in(typed.Args[1:]...)
		}
		if typed.Name == "jsonencode" || typed.Name == "yamlencode" {
			// The secret is the whole text, so "key" is a member like any other.
			for _, argument := range typed.Args {
				if object, ok := argument.(*hclsyntax.ObjectConsExpr); ok && slices.ContainsFunc(object.Items, func(item hclsyntax.ObjectConsItem) bool { return f.key(item) == "key" && in(item.ValueExpr) }) {
					return true
				}
			}
		}
		chosen, known := secretArguments[typed.Name]
		if !known {
			return in(typed.Args...)
		}
		return slices.ContainsFunc(chosen, func(i int) bool { return i < len(typed.Args) && in(typed.Args[i]) })
	}
	return false // a reference, or the result of a comparison
}

// uncommented is the clean text of a line from a place on, without comments.
func (f *sourceFile) uncommented(start, end int) string {
	var out strings.Builder
	for _, comment := range f.comments {
		if comment.End.Byte <= start || comment.Start.Byte >= end {
			continue
		}
		if comment.Start.Byte > start {
			out.WriteString(f.clean(start, comment.Start.Byte))
		}
		start = min(comment.End.Byte, end)
	}
	if start < end {
		out.WriteString(f.clean(start, end))
	}
	return out.String()
}
