package sdk

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"strings"
)

// RenderHTMLTemplate binds data into a named html/template template and
// returns the rendered HTML.
//
// It exists so plugins stop concatenating user-controlled values into raw
// HTML. html/template applies contextual auto-escaping for text, attributes,
// URLs, and JavaScript contexts, so a malicious value such as
// "<script>alert(1)</script>" is emitted as text instead of executable markup
// (ADR 0009). The template itself is trusted code: only the data is escaped.
//
// An empty name or empty template body is rejected rather than rendered.
// Missing map keys make Execute fail ("missingkey=error") instead of silently
// rendering "<no value>".
//
// A plugin that renders the same fixed template repeatedly should parse it once
// with ParseHTMLTemplate and call Render on the result; RenderHTMLTemplate
// keeps the one-shot form for ad-hoc pages and existing callers.
func RenderHTMLTemplate(name, tmplText string, data any) (string, error) {
	parsed, err := ParseHTMLTemplate(name, tmplText)
	if err != nil {
		return "", err
	}
	return parsed.Render(data)
}

// HTMLTemplate is one parsed html/template plus its display name. A parsed
// template is immutable and safe for concurrent Execute calls, so a plugin can
// share one value across every event and every goroutine. Each Render writes to
// its own buffer, so concurrent cards never mix output.
type HTMLTemplate struct {
	name string
	tmpl *template.Template
}

// ParseHTMLTemplate validates and parses one template. It applies the same
// name/content checks and "missingkey=error" option as RenderHTMLTemplate.
func ParseHTMLTemplate(name, tmplText string) (*HTMLTemplate, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("html template name is required")
	}
	if strings.TrimSpace(tmplText) == "" {
		return nil, errors.New("html template content is required")
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(tmplText)
	if err != nil {
		return nil, fmt.Errorf("parse html template %q: %w", name, err)
	}
	return &HTMLTemplate{name: name, tmpl: tmpl}, nil
}

// Render executes the parsed template with data. The receiver must not be nil.
func (t *HTMLTemplate) Render(data any) (string, error) {
	if t == nil || t.tmpl == nil {
		return "", errors.New("html template is not parsed")
	}
	var output bytes.Buffer
	if err := t.tmpl.Execute(&output, data); err != nil {
		return "", fmt.Errorf("execute html template %q: %w", t.name, err)
	}
	return output.String(), nil
}
