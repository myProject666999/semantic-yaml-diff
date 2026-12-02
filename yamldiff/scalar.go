// Package yamldiff implements a small YAML subset parser, semantic diffing and
// comment-preserving merge output using only the Go standard library.
//
// The supported subset is:
//
//   - block mappings and block sequences (sequence items may be mappings),
//   - plain, single-quoted and double-quoted scalars,
//   - single-line flow sequences ([a, b]) and flow mappings ({x: 1}),
//   - '#' comments (full-line and trailing).
//
// Anchors, aliases, tags, multi-document streams and block scalars are outside
// the subset; encountering them yields a *ParseError carrying a 1-based line
// and column. Error text never echoes source text.
//
// Scalar typing follows the YAML 1.2 core schema: only true/True/TRUE and
// false/False/FALSE are booleans (yes/no stay strings); '~', null/Null/NULL
// and the empty value are null and compare equal; integers are decimal,
// 0o octal and 0x hexadecimal (a leading zero is decimal, so 080 == 80 and
// 0x1F == 31); values with a dot or exponent are floats (1 != 1.0); quoted
// scalars are always strings ("1" != 1).
//
// Diff and Apply share the same alignment/matching code (see match.go).
package yamldiff

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Type is the resolved YAML 1.2 core scalar type.
type Type int

const (
	// TypeNull is the null type: '~', null/Null/NULL and the empty value.
	TypeNull Type = iota
	// TypeBool is the boolean type: true/True/TRUE and false/False/FALSE.
	TypeBool
	// TypeInt is the integer type (decimal, 0o octal, 0x hexadecimal).
	TypeInt
	// TypeFloat is the floating-point type (contains '.' or an exponent).
	TypeFloat
	// TypeString is the string type, including every quoted scalar.
	TypeString
)

// String returns the canonical lower-case type name.
func (t Type) String() string {
	switch t {
	case TypeNull:
		return "null"
	case TypeBool:
		return "bool"
	case TypeInt:
		return "int"
	case TypeFloat:
		return "float"
	case TypeString:
		return "string"
	default:
		return "unknown"
	}
}

// Value is a resolved scalar value.
type Value struct {
	// Type is the resolved scalar type.
	Type Type
	// Bool holds the boolean value for TypeBool.
	Bool bool
	// Int holds the integer value for TypeInt (arbitrary precision).
	Int big.Int
	// Float holds the floating-point value for TypeFloat.
	Float float64
	// Str holds the string content for TypeString (quotes removed and
	// escapes processed for quoted scalars; the raw lexeme for plain ones).
	Str string
	// Raw is the original source lexeme exactly as written (e.g. "080",
	// `"1"`, `True`). It is used for human-readable change output.
	Raw string
	// Quoted reports whether the scalar was written with quotes. A quoted
	// scalar always has Type == TypeString.
	Quoted bool
}

// Display renders the value for change text output. Null renders as "null";
// every other scalar renders its original source lexeme so that spellings
// such as 080/80 (equal, no change) and 1/"1" (different) stay visible when
// a change is reported.
func (v *Value) Display() string {
	if v == nil {
		return ""
	}
	if v.Type == TypeNull {
		return "null"
	}
	return v.Raw
}

// KeyIdentity returns a type-distinct identity used for list matching keys
// and map key equality. Because the type is part of the identity, the integer
// 8080 and the string "8080" are different keys.
func (v *Value) KeyIdentity() string {
	if v == nil {
		return "null:"
	}
	switch v.Type {
	case TypeNull:
		return "null:"
	case TypeBool:
		if v.Bool {
			return "bool:true"
		}
		return "bool:false"
	case TypeInt:
		return "int:" + v.Int.String()
	case TypeFloat:
		return "float:" + strconv.FormatFloat(v.Float, 'g', -1, 64)
	case TypeString:
		return "str:" + v.Str
	default:
		return "unknown:" + v.Raw
	}
}

// ValuesEqual reports whether two resolved scalars are equal under the
// YAML 1.2 core rules implemented by this package.
func ValuesEqual(a, b *Value) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Type != b.Type {
		return false
	}
	switch a.Type {
	case TypeNull:
		return true
	case TypeBool:
		return a.Bool == b.Bool
	case TypeInt:
		return a.Int.Cmp(&b.Int) == 0
	case TypeFloat:
		return a.Float == b.Float
	case TypeString:
		return a.Str == b.Str
	default:
		return false
	}
}

// sensitiveKeys are the key names whose values must be redacted in every
// textual output. Comparison is case-insensitive after removing '-' and '_'.
var sensitiveKeys = map[string]bool{
	"password":   true,
	"secret":     true,
	"token":      true,
	"apikey":     true,
	"privatekey": true,
}

// NormalizeKey normalizes a mapping key for the sensitive-key test: lower
// case, with '-' and '_' removed.
func NormalizeKey(key string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
}

// IsSensitiveKey reports whether a mapping key name denotes a sensitive
// value (password, secret, token, apiKey, privateKey and common spellings).
func IsSensitiveKey(key string) bool {
	return sensitiveKeys[NormalizeKey(key)]
}

const redacted = "<redacted>"

// resolvePlain resolves an unquoted scalar lexeme (already trimmed) according
// to the YAML 1.2 core schema rules required by the task.
func resolvePlain(raw string) *Value {
	v := &Value{Raw: raw}
	switch raw {
	case "", "~", "null", "Null", "NULL":
		v.Type = TypeNull
		return v
	case "true", "True", "TRUE":
		v.Type = TypeBool
		v.Bool = true
		return v
	case "false", "False", "FALSE":
		v.Type = TypeBool
		v.Bool = false
		return v
	}

	if n, neg, ok := parseIntegerLiteral(raw); ok {
		v.Type = TypeInt
		v.Int.Set(n)
		if neg {
			v.Int.Neg(&v.Int)
		}
		return v
	}

	switch raw {
	case ".inf", "+.inf":
		v.Type = TypeFloat
		v.Float = math.Inf(1)
		return v
	case "-.inf":
		v.Type = TypeFloat
		v.Float = math.Inf(-1)
		return v
	case ".nan":
		v.Type = TypeFloat
		v.Float = math.NaN()
		return v
	}

	if isFloatLiteral(raw) {
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			v.Type = TypeFloat
			v.Float = f
			return v
		}
	}

	// Everything else (yes, no, web, URLs, malformed numbers, ...) is a
	// plain string.
	v.Type = TypeString
	v.Str = raw
	return v
}

// parseIntegerLiteral accepts decimal ([+-]?[0-9]+), 0o/0O octal and
// 0x/0X hexadecimal. A leading zero on a decimal token is still read as
// decimal (so "080" -> 80 and "010" -> 10), per the task specification.
func parseIntegerLiteral(raw string) (n *big.Int, neg bool, ok bool) {
	s := raw
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
		if s == "" {
			return nil, false, false
		}
	}
	base := 10
	switch {
	case strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O"):
		base = 8
		s = s[2:]
	case strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X"):
		base = 16
		s = s[2:]
	}
	if s == "" {
		return nil, false, false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		digit := -1
		switch {
		case c >= '0' && c <= '9':
			digit = int(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			digit = int(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			digit = int(c-'A') + 10
		}
		if digit < 0 || digit >= base {
			return nil, false, false
		}
	}
	n = new(big.Int)
	if _, ok := n.SetString(s, base); !ok {
		return nil, false, false
	}
	return n, neg, true
}

// isFloatLiteral reports whether raw has the shape of a YAML core float:
// a decimal mantissa containing a '.' or an explicit exponent. Special
// floats (.inf, -.inf, +.inf, .nan) are also accepted.
func isFloatLiteral(raw string) bool {
	s := raw
	if s == ".inf" || s == "+.inf" || s == "-.inf" || s == ".nan" {
		return true
	}
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	hasDot := strings.Contains(s, ".")
	hasExp := false
	for i := 0; i < len(s); i++ {
		if s[i] == 'e' || s[i] == 'E' {
			hasExp = true
			break
		}
	}
	if !hasDot && !hasExp {
		return false
	}
	// Validate the general shape with ParseFloat downstream; here just make
	// sure there is at least one digit.
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			return true
		}
	}
	return false
}

// unquoteDouble processes a double-quoted YAML scalar body (without the
// surrounding quotes), handling the common escape sequences and \uXXXX.
func unquoteDouble(body string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(body) {
			return "", strconv.ErrSyntax
		}
		switch body[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case '/':
			b.WriteByte('/')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case '0':
			b.WriteByte(0)
		case 'a':
			b.WriteByte('\a')
		case 'v':
			b.WriteByte('\v')
		case 'x':
			if i+2 >= len(body) {
				return "", strconv.ErrSyntax
			}
			h := body[i+1 : i+3]
			v, err := strconv.ParseUint(h, 16, 8)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 2
		case 'u':
			if i+4 >= len(body) {
				return "", strconv.ErrSyntax
			}
			h := body[i+1 : i+5]
			v, err := strconv.ParseUint(h, 16, 16)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 4
		case 'U':
			if i+8 >= len(body) {
				return "", strconv.ErrSyntax
			}
			h := body[i+1 : i+9]
			v, err := strconv.ParseUint(h, 16, 32)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 8
		default:
			// Unknown escape: keep the escaped character literally.
			b.WriteByte(body[i])
		}
	}
	return b.String(), nil
}

// unquoteSingle processes a single-quoted YAML scalar body; ” is an
// escaped single quote.
func unquoteSingle(body string) string {
	return strings.ReplaceAll(body, "''", "'")
}
