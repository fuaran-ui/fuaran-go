package renderer

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// A tiny string-HTML builder + the escaping floor. The renderer emits HTML
// strings — no DOM, no template engine, stdlib only. This file is the single
// seam where a Go string becomes HTML, so the escaping floor lives here
// (mirroring the sibling hosts' escaping floors).
//
// Attribute VALUES are escaped here; attribute KEYS the caller passes are
// renderer-controlled (the class vocabulary, data-* markers, ARIA keys) —
// untrusted keys never reach this file (the URL seams are filtered upstream in
// sanitize.go). Attribute order is the callers' slice order, so output is
// deterministic and diffable.

type attr struct {
	name  string
	value string
}

// escapeText escapes a string for HTML text content in one byte-slice pass,
// returning value unchanged with zero allocation when no metacharacter appears.
func escapeText(value string) string {
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '&', '<', '>':
			var sb strings.Builder
			sb.Grow(len(value) + 16)
			sb.WriteString(value[:i])
			writeEscapedTextFrom(&sb, value, i)
			return sb.String()
		}
	}
	return value
}

func writeEscapedText(sb *strings.Builder, value string) {
	writeEscapedTextFrom(sb, value, 0)
}

func writeEscapedTextFrom(sb *strings.Builder, value string, start int) {
	last := start
	for i := start; i < len(value); i++ {
		var esc string
		switch value[i] {
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		default:
			continue
		}
		if i > last {
			sb.WriteString(value[last:i])
		}
		sb.WriteString(esc)
		last = i + 1
	}
	if last < len(value) {
		sb.WriteString(value[last:])
	}
}

// escapeAttr escapes a string for a double-quoted HTML attribute value in one
// byte-slice pass, returning value unchanged when no metacharacter appears.
func escapeAttr(value string) string {
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '&', '<', '>', '"', '\'':
			var sb strings.Builder
			sb.Grow(len(value) + 16)
			sb.WriteString(value[:i])
			writeEscapedAttrFrom(&sb, value, i)
			return sb.String()
		}
	}
	return value
}

func writeEscapedAttr(sb *strings.Builder, value string) {
	writeEscapedAttrFrom(sb, value, 0)
}

func writeEscapedAttrFrom(sb *strings.Builder, value string, start int) {
	last := start
	for i := start; i < len(value); i++ {
		var esc string
		switch value[i] {
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '"':
			esc = "&quot;"
		case '\'':
			esc = "&#x27;"
		default:
			continue
		}
		if i > last {
			sb.WriteString(value[last:i])
		}
		sb.WriteString(esc)
		last = i + 1
	}
	if last < len(value) {
		sb.WriteString(value[last:])
	}
}

func writeAttrs(sb *strings.Builder, attrs []attr) {
	for _, a := range attrs {
		sb.WriteByte(' ')
		sb.WriteString(a.name)
		sb.WriteString(`="`)
		writeEscapedAttr(sb, a.value)
		sb.WriteByte('"')
	}
}

func writeOpenTag(sb *strings.Builder, tag string, attrs []attr) {
	sb.WriteByte('<')
	sb.WriteString(tag)
	writeAttrs(sb, attrs)
	sb.WriteByte('>')
}

func writeCloseTag(sb *strings.Builder, tag string) {
	sb.WriteString("</")
	sb.WriteString(tag)
	sb.WriteByte('>')
}

func writeVoidElement(sb *strings.Builder, tag string, attrs []attr) {
	sb.WriteByte('<')
	sb.WriteString(tag)
	writeAttrs(sb, attrs)
	sb.WriteString(" />")
}

func writeTextElement(sb *strings.Builder, tag string, attrs []attr, text string) {
	writeOpenTag(sb, tag, attrs)
	writeEscapedText(sb, text)
	writeCloseTag(sb, tag)
}

func writeRawElement(sb *strings.Builder, tag string, attrs []attr, inner string) {
	writeOpenTag(sb, tag, attrs)
	sb.WriteString(inner)
	writeCloseTag(sb, tag)
}

// element renders a non-void element with pre-escaped/pre-rendered inner HTML.
func element(tag string, attrs []attr, inner string) string {
	var sb strings.Builder
	sb.Grow(len(tag)*2 + len(inner) + len(attrs)*16 + 5)
	writeRawElement(&sb, tag, attrs, inner)
	return sb.String()
}

// voidElement renders a void element (input / img / …) — self-closing.
func voidElement(tag string, attrs []attr) string {
	var sb strings.Builder
	sb.Grow(len(tag) + len(attrs)*16 + 4)
	writeVoidElement(&sb, tag, attrs)
	return sb.String()
}

// textElement renders an element whose only child is escaped text content.
func textElement(tag string, attrs []attr, text string) string {
	var sb strings.Builder
	sb.Grow(len(tag)*2 + len(text) + len(attrs)*16 + 5)
	writeTextElement(&sb, tag, attrs, text)
	return sb.String()
}

// entityEncode emits every UTF-16 code unit of the string as a decimal HTML
// entity (&#78;) — the protected-link emission (see renderer link). Code-unit
// iteration (not code points) matches the sibling hosts' per-char encode
// exactly, keeping the emissions byte-identical across hosts.
func entityEncode(value string) string {
	var sb strings.Builder
	for _, u := range utf16.Encode([]rune(value)) {
		sb.WriteString("&#")
		sb.WriteString(strconv.Itoa(int(u)))
		sb.WriteByte(';')
	}
	return sb.String()
}
