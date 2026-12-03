package metacapi

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Field is a user_data key whose value is normalised and hashed.
type Field string

// The eleven hashed user_data fields.
const (
	FieldEmail       Field = "em"
	FieldPhone       Field = "ph"
	FieldFirstName   Field = "fn"
	FieldLastName    Field = "ln"
	FieldDateOfBirth Field = "db"
	FieldGender      Field = "ge"
	FieldCity        Field = "ct"
	FieldState       Field = "st"
	FieldZip         Field = "zp"
	FieldCountry     Field = "country"
	FieldExternalID  Field = "external_id"
)

// Normalize returns the form Meta hashes. ok is false when the value has no usable form (empty,
// invalid, or unrecognised) or is already hashed.
func Normalize(f Field, value string) (normalized string, ok bool) {
	return normalize(f, value, time.Now().UTC().Year())
}

// Hash returns what is sent for value: the lowercase hex SHA-256 of its normalised form, or the
// value itself when it is already hashed. ok is false when the field must be left out.
func Hash(f Field, value string) (wire string, ok bool) {
	return hash(f, value, time.Now().UTC().Year())
}

// hash is Hash with the current year, which bounds a date of birth, as a parameter.
func hash(f Field, value string, year int) (string, bool) {
	if !utf8.ValidString(value) {
		return "", false
	}
	if wire, ok := prehashed(value); ok {
		return wire, true
	}
	normalized, ok := normalize(f, value, year)
	if !ok {
		return "", false
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:]), true
}

// normalize is Normalize with the current year, which bounds a date of birth, as a parameter.
func normalize(f Field, value string, year int) (string, bool) {
	if !utf8.ValidString(value) {
		return "", false
	}
	if _, ok := prehashed(value); ok {
		return "", false
	}
	var v string
	switch f {
	case FieldEmail:
		if v = trim(lower(value)); !email.MatchString(v) {
			return "", false
		}
	case FieldPhone:
		v = strings.TrimLeft(keep(value, isDigit), "0")
	case FieldFirstName, FieldLastName:
		v = lower(keep(value, func(r rune) bool { return !isSpace(r) && !strings.ContainsRune(punctuation, r) }))
	case FieldCity:
		if v = lower(keep(value, isAlnum)); v != "" && !isLower(rune(v[0])) {
			return "", false
		}
	case FieldState:
		v = code(value, states)
	case FieldCountry:
		v = code(value, countries)
	case FieldZip:
		v, _, _ = strings.Cut(lower(value), "-")
		if v = trim(v); utf8.RuneCountInString(v) < 2 {
			return "", false
		}
	case FieldDateOfBirth:
		v = dateOfBirth(value, year)
	case FieldGender:
		v = genders[trim(lower(value))]
	case FieldExternalID:
		v = lower(keep(value, func(r rune) bool { return !isSpace(r) }))
	}
	return v, v != ""
}

var (
	// hexDigest is a SHA-256 or MD5 digest in hex, either case.
	hexDigest = regexp.MustCompile(`^(?:[0-9A-Fa-f]{64}|[0-9A-Fa-f]{32})$`)
	// email is the address pattern of Meta's parameter builder, matched after lowercasing.
	email = regexp.MustCompile("^[A-Za-z0-9_!#$%&'*+/=?^`{|}~-]+(?:\\.[A-Za-z0-9_!#$%&'*+/=?^`{|}~-]+)*@(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$")
	// digitGroups finds the runs of ASCII digits in a date of birth.
	digitGroups = regexp.MustCompile(`[0-9]+`)
	// appendixTokens are the short appendices a parameter builder puts after a hash.
	appendixTokens = []string{"AQ", "Ag", "Aw", "BA", "BQ", "Bg"}
)

// punctuation is the ASCII punctuation removed from names.
const punctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

// prehashed returns what is sent for a value that is already hashed: a hex digest lowercased, or
// a digest followed by a parameter builder's appendix unchanged. ok is false for any other value.
func prehashed(value string) (wire string, ok bool) {
	v := trim(value)
	if hexDigest.MatchString(v) {
		return strings.ToLower(v), true
	}
	if i := strings.LastIndexByte(v, '.'); i >= 0 && hexDigest.MatchString(v[:i]) {
		if tail := v[i+1:]; slices.Contains(appendixTokens, tail) || utf8.RuneCountInString(tail) == 8 {
			return v, true
		}
	}
	return "", false
}

// isSpace reports whether r is whitespace as JavaScript's \s defines it.
func isSpace(r rune) bool {
	switch {
	case r >= '\t' && r <= '\r', r == ' ', r == 0xA0, r == 0x1680, r >= 0x2000 && r <= 0x200A,
		r == 0x2028, r == 0x2029, r == 0x202F, r == 0x205F, r == 0x3000, r == 0xFEFF:
		return true
	}
	return false
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }
func isLower(r rune) bool { return r >= 'a' && r <= 'z' }
func isAlnum(r rune) bool { return isLower(r) || r >= 'A' && r <= 'Z' || isDigit(r) }

// trim removes whitespace at both ends.
func trim(s string) string { return strings.TrimFunc(s, isSpace) }

// lower is Unicode full lowercasing without locale rules. A Caser holds state, so each call has
// its own.
func lower(s string) string { return cases.Lower(language.Und).String(s) }

// keep returns the runes of s for which ok is true.
func keep(s string, ok func(r rune) bool) string {
	return strings.Map(func(r rune) rune {
		if ok(r) {
			return r
		}
		return -1
	}, s)
}

// code returns a state or country code: two letters as they are, or a name of table.
func code(value string, table map[string]string) string {
	v := keep(trim(lower(value)), isLower)
	if len(v) == 2 {
		return v
	}
	return table[v]
}

// dateOfBirth returns the date in value as YYYYMMDD, or "".
func dateOfBirth(value string, year int) string {
	groups := digitGroups.FindAllString(value, -1)
	if len(groups) >= 3 {
		var n [3]int
		for i := range n {
			var err error
			if n[i], err = strconv.Atoi(groups[i]); err != nil {
				return "" // too large for any part of a date
			}
		}
		var y, m, d int
		switch {
		case n[0] > 31:
			y, m, d = n[0], n[1], n[2]
		case n[1] > 31:
			y, m, d = n[1], n[2], n[0]
		default:
			y, m, d = n[2], n[0], n[1]
		}
		if m > 12 {
			m, d = d, m
		}
		if y < 1800 || y > year+1 || m < 1 || m > 12 || d < 1 || d > daysIn(y, m) {
			return ""
		}
		return fmt.Sprintf("%04d%02d%02d", y, m, d)
	}
	if len(groups) == 1 && len(groups[0]) == 8 {
		return groups[0]
	}
	return ""
}

// daysIn returns the number of days of month m in year y.
func daysIn(y, m int) int {
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
