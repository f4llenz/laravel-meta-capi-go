package metacapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// vectors is the part of testdata/normalization-vectors.json these tests read.
type vectors struct {
	Schema string `json:"schema"`
	PII    []struct {
		ID         string  `json:"id"`
		Field      string  `json:"field"`
		Input      string  `json:"input"`
		Kind       string  `json:"kind"`
		Normalized *string `json:"normalized"`
		SHA256     *string `json:"sha256"`
		Wire       *string `json:"wire"`
		Others     []struct {
			Authority  string  `json:"authority"`
			Normalized *string `json:"normalized"`
			SHA256     *string `json:"sha256"`
		} `json:"others"`
	} `json:"pii"`
	Tables struct {
		St      map[string]string   `json:"st"`
		Country map[string]string   `json:"country"`
		Ge      map[string][]string `json:"ge"`
	} `json:"tables"`
	Cookies []jsontext.Value `json:"cookies"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	data, err := os.ReadFile("testdata/normalization-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if v.Schema != "meta-capi-normalization-vectors/2" {
		t.Fatalf("schema %q, want meta-capi-normalization-vectors/2", v.Schema)
	}
	counts := []int{len(v.PII), len(v.Cookies), len(v.Tables.St), len(v.Tables.Country), len(v.Tables.Ge["m"]), len(v.Tables.Ge["f"]), len(v.Tables.Ge)}
	if want := []int{189, 29, 63, 272, 37, 38, 2}; fmt.Sprint(counts) != fmt.Sprint(want) {
		t.Fatalf("counts (pii, cookies, st, country, ge m, ge f, ge keys) = %v, want %v", counts, want)
	}
	return v
}

func str(p *string) string {
	if p == nil {
		return "<null>"
	}
	return *p
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestVectors(t *testing.T) {
	t.Parallel()
	v := loadVectors(t)
	kinds := map[string]int{}
	for _, c := range v.PII {
		kinds[c.Kind]++
		f := metacapi.Field(c.Field)

		// The case is consistent with its kind, and its digest is the SHA-256 of normalized.
		switch c.Kind {
		case "normalize":
			if c.Normalized == nil || c.SHA256 == nil || c.Wire == nil || *c.SHA256 != digest(*c.Normalized) || *c.Wire != *c.SHA256 {
				t.Errorf("%s: kind normalize needs wire = sha256 = SHA-256(normalized); got %s, %s, %s", c.ID, str(c.Normalized), str(c.SHA256), str(c.Wire))
			}
		case "prehashed":
			if c.Normalized != nil || c.SHA256 != nil || c.Wire == nil {
				t.Errorf("%s: kind prehashed needs only wire", c.ID)
			}
		case "drop":
			if c.Normalized != nil || c.SHA256 != nil || c.Wire != nil {
				t.Errorf("%s: kind drop needs no value", c.ID)
			}
		default:
			t.Errorf("%s: unknown kind %q", c.ID, c.Kind)
		}
		for _, o := range c.Others {
			if o.Normalized != nil && o.SHA256 != nil && *o.SHA256 != digest(*o.Normalized) {
				t.Errorf("%s: the %s digest isn't SHA-256(%q)", c.ID, o.Authority, *o.Normalized)
			}
		}

		normalized, ok := metacapi.Normalize(f, c.Input)
		if want := c.Normalized; ok != (want != nil) || ok && normalized != *want {
			t.Errorf("%s: Normalize(%s, %q) = %q, %v; want %s", c.ID, c.Field, c.Input, normalized, ok, str(want))
		}
		wire, ok := metacapi.Hash(f, c.Input)
		if want := c.Wire; ok != (want != nil) || ok && wire != *want {
			t.Errorf("%s: Hash(%s, %q) = %q, %v; want %s", c.ID, c.Field, c.Input, wire, ok, str(want))
		}
	}
	if kinds["normalize"] == 0 || kinds["prehashed"] == 0 || kinds["drop"] == 0 {
		t.Errorf("kinds %v, want each of normalize, prehashed and drop", kinds)
	}
}

func TestTables(t *testing.T) {
	t.Parallel()
	v := loadVectors(t)
	genders := map[string]string{}
	for code, words := range v.Tables.Ge {
		for _, word := range words {
			if _, dup := genders[word]; dup {
				t.Errorf("gender word %q is in both lists", word)
			}
			genders[word] = code
		}
	}
	tables := []struct {
		field     metacapi.Field
		goTable   map[string]string
		fileTable map[string]string
	}{
		{metacapi.FieldState, metacapi.States, v.Tables.St},
		{metacapi.FieldCountry, metacapi.Countries, v.Tables.Country},
		{metacapi.FieldGender, metacapi.Genders, genders},
	}
	for _, tc := range tables {
		for k, want := range tc.fileTable {
			if got, ok := tc.goTable[k]; !ok || got != want {
				t.Errorf("%s: Go table[%q] = %q, %v; the file has %q", tc.field, k, got, ok, want)
			}
			if got, ok := metacapi.Normalize(tc.field, k); !ok || got != want {
				t.Errorf("Normalize(%s, %q) = %q, %v; want %q", tc.field, k, got, ok, want)
			}
		}
		for k, got := range tc.goTable {
			if _, ok := tc.fileTable[k]; !ok {
				t.Errorf("%s: Go table has %q: %q, which the file does not", tc.field, k, got)
			}
		}
		if !maps.Equal(tc.goTable, tc.fileTable) {
			t.Errorf("%s: Go table differs from the file", tc.field)
		}
	}
}

func TestDateOfBirthYearBound(t *testing.T) {
	t.Parallel()
	const year = 2026
	tests := []struct {
		input string
		want  string // "" when dropped
	}{
		{"1799-01-15", ""},
		{"1800-01-15", "18000115"},
		{"2026-01-15", "20260115"},
		{"2027-12-31", "20271231"},
		{"2028-01-01", ""},
		{"01/15/1799", ""},
		{"01/15/1800", "18000115"},
		{"12/31/2027", "20271231"},
		{"01/01/2028", ""},
		{"20280101", "20280101"}, // eight digits are taken as they are
	}
	for _, tc := range tests {
		got, ok := metacapi.NormalizeIn(metacapi.FieldDateOfBirth, tc.input, year)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("normalize(db, %q, %d) = %q, %v; want %q", tc.input, year, got, ok, tc.want)
		}
		wire, ok := metacapi.HashIn(metacapi.FieldDateOfBirth, tc.input, year)
		if want := digest(tc.want); tc.want != "" && (!ok || wire != want) || tc.want == "" && ok {
			t.Errorf("hash(db, %q, %d) = %q, %v; want the digest of %q", tc.input, year, wire, ok, tc.want)
		}
	}

	// The public functions use the current UTC year.
	now := time.Now().UTC().Year()
	if _, ok := metacapi.Normalize(metacapi.FieldDateOfBirth, fmt.Sprintf("%d-01-01", now+1)); !ok {
		t.Errorf("Normalize dropped a date in the next year")
	}
	if _, ok := metacapi.Normalize(metacapi.FieldDateOfBirth, fmt.Sprintf("%d-01-01", now+2)); ok {
		t.Errorf("Normalize kept a date two years ahead")
	}
}

func TestInvalidUTF8IsDropped(t *testing.T) {
	t.Parallel()
	fields := []metacapi.Field{
		metacapi.FieldEmail, metacapi.FieldPhone, metacapi.FieldFirstName, metacapi.FieldLastName,
		metacapi.FieldDateOfBirth, metacapi.FieldGender, metacapi.FieldCity, metacapi.FieldState,
		metacapi.FieldZip, metacapi.FieldCountry, metacapi.FieldExternalID,
	}
	// Each input is valid for its field apart from one byte that is not UTF-8.
	inputs := map[metacapi.Field]string{
		metacapi.FieldEmail:       "zelda\xff@example.org",
		metacapi.FieldPhone:       "+44 7700 900123\xff",
		metacapi.FieldFirstName:   "Zelda\xff",
		metacapi.FieldLastName:    "Fitzgerald-Quux\xc3",
		metacapi.FieldDateOfBirth: "1990-01-15\xff",
		metacapi.FieldGender:      "f\xff",
		metacapi.FieldCity:        "London\xff",
		metacapi.FieldState:       "ca\xff",
		metacapi.FieldZip:         "m1 1ae\xff",
		metacapi.FieldCountry:     "gb\xff",
		metacapi.FieldExternalID:  "user-42\xff",
	}
	for _, f := range fields {
		input := inputs[f]
		valid := strings.ToValidUTF8(input, "")
		if _, ok := metacapi.Hash(f, valid); !ok {
			t.Fatalf("%s: the valid twin %q is dropped; the case proves nothing", f, valid)
		}
		if got, ok := metacapi.Normalize(f, input); ok {
			t.Errorf("Normalize(%s, %q) = %q, want dropped", f, input, got)
		}
		if got, ok := metacapi.Hash(f, input); ok {
			t.Errorf("Hash(%s, %q) = %q, want dropped", f, input, got)
		}
	}
	// An already hashed value with an invalid byte after the dot is dropped too.
	hashed := strings.Repeat("a", 64) + ".abcdefg\xff"
	if got, ok := metacapi.Hash(metacapi.FieldEmail, hashed); ok {
		t.Errorf("Hash(em, %q) = %q, want dropped", hashed, got)
	}
}

func TestGoOnlyCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		field metacapi.Field
		input string
		want  string // "" when dropped
	}{
		// U+017F folds to s under case-insensitive matching; the builder's pattern does not match it.
		{metacapi.FieldEmail, "a@ſ.com", ""},
		{metacapi.FieldEmail, "a@s.com", "a@s.com"},
		// A day the month does not have, and a group too large for an int.
		{metacapi.FieldDateOfBirth, "1990-04-31", ""},
		{metacapi.FieldDateOfBirth, "1990-04-99999999999999999999", ""},
		{metacapi.FieldDateOfBirth, "2000-02-29", "20000229"},
		{metacapi.Field("xx"), "value", ""},
		{metacapi.FieldEmail, "", ""},
	}
	for _, tc := range tests {
		got, ok := metacapi.Normalize(tc.field, tc.input)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("Normalize(%s, %q) = %q, %v; want %q", tc.field, tc.input, got, ok, tc.want)
		}
	}
}

func TestHashConcurrent(t *testing.T) {
	t.Parallel()
	inputs := []struct {
		field metacapi.Field
		input string
	}{
		{metacapi.FieldFirstName, "ΟΔΥΣΣΕΥΣ"},
		{metacapi.FieldLastName, "Fitzgerald-Quux"},
		{metacapi.FieldEmail, "Zelda.Quux@Example.org"},
		{metacapi.FieldCity, "İstanbul"},
	}
	want := make([]string, len(inputs))
	for i, in := range inputs {
		want[i], _ = metacapi.Hash(in.field, in.input)
	}
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			for range 50 {
				for i, in := range inputs {
					if got, _ := metacapi.Hash(in.field, in.input); got != want[i] {
						t.Errorf("Hash(%s, %q) = %q in a goroutine, want %q", in.field, in.input, got, want[i])
					}
				}
			}
		})
	}
	wg.Wait()
}
