package wire

import (
	"regexp"
	"strings"
)

// CSSRefusalAttribute marks an element whose CSS value was refused at emission,
// naming the offending slot and never echoing the refused value.
const CSSRefusalAttribute = "data-fuaran-css-refused"

var (
	cssForbiddenChars        = ";{}" + string(rune(92))
	cssForbiddenFunctions    = []string{"url(", "expression(", "image-set(", "src(", "cross-fade("}
	fuaranCustomPropRe       = regexp.MustCompile(`^--fuaran-[a-z0-9-]+$`)
	srcDocTagSpanRe          = regexp.MustCompile(`<[^>]*>`)
	srcDocScriptOpenRe       = regexp.MustCompile(`(?i)<script(?:[\s/>]|$)`)
	srcDocEventHandlerAttrRe = regexp.MustCompile(`(?i)(?:^|[\s/])on[a-z]+\s*=`)
	srcDocScriptProtocolRe   = regexp.MustCompile(`(?i)(?:javascript|vbscript)\s*:`)
)

func asciiLowerString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func hasBalancedCSSBrackets(value string) bool {
	var stack []rune
	for _, ch := range value {
		switch ch {
		case '(':
			stack = append(stack, ')')
		case '[':
			stack = append(stack, ']')
		case '{':
			stack = append(stack, '}')
		case ')', ']', '}':
			if len(stack) == 0 || stack[len(stack)-1] != ch {
				return false
			}
			stack = stack[:len(stack)-1]
		}
	}
	return len(stack) == 0
}

// IsSafeCSSValue reports whether value is safe to concatenate into an HTML
// style attribute CSS declaration.
func IsSafeCSSValue(value string) bool {
	for _, ch := range value {
		if ch < ' ' || ch == 0x7f || strings.ContainsRune(cssForbiddenChars, ch) {
			return false
		}
	}
	if strings.Contains(value, "/*") {
		return false
	}
	if !hasBalancedCSSBrackets(value) {
		return false
	}
	var b strings.Builder
	for _, ch := range value {
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' && ch != '\f' && ch != '\v' {
			b.WriteRune(ch)
		}
	}
	squashed := asciiLowerString(b.String())
	for _, fn := range cssForbiddenFunctions {
		if strings.Contains(squashed, fn) {
			return false
		}
	}
	return true
}

// IsSafeStyleContentValue reports whether value is safe inside a raw <style>
// block as well as an inline style attribute (IsSafeCSSValue without < or >).
func IsSafeStyleContentValue(value string) bool {
	return IsSafeCSSValue(value) && !strings.ContainsAny(value, "<>")
}

// IsFuaranCustomPropertyName reports whether name conforms to ^--fuaran-[a-z0-9-]+$.
func IsFuaranCustomPropertyName(name string) bool {
	return fuaranCustomPropRe.MatchString(name)
}

// IsSafeThemeScopeValue reports whether value is non-whitespace and passes
// IsSafeStyleContentValue for use in Box.themeScope.
func IsSafeThemeScopeValue(value string) bool {
	return strings.TrimSpace(value) != "" && IsSafeStyleContentValue(value)
}

// FindSrcDocUnsafeReason inspects an Embed.srcDoc payload for active constructs
// (<script elements, inline on*= handlers, or javascript:/vbscript: protocol URIs).
func FindSrcDocUnsafeReason(html string) (string, bool) {
	if srcDocScriptOpenRe.MatchString(html) {
		return "inline HTML must not contain <script> elements", true
	}
	for _, tag := range srcDocTagSpanRe.FindAllString(html, -1) {
		if srcDocEventHandlerAttrRe.MatchString(tag) {
			return "inline HTML must not contain inline on* event-handler attributes", true
		}
		if srcDocScriptProtocolRe.MatchString(tag) {
			return "inline HTML must not contain javascript:/vbscript: protocol URIs", true
		}
	}
	return "", false
}
