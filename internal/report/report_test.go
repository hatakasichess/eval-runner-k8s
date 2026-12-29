package report

import (
	"strings"
	"testing"
)

const nonce = "5f1c"

func TestAccepted(t *testing.T) {
	r, err := Parse([]byte(`{"nonce":"5f1c","passed":true,"reason":"all-correct","detail":"3 cases","tests":{"a":"passed","b":"skipped"}}`), nonce)
	if err != nil || !*r.Passed || r.Reason != "all-correct" || r.Detail != "3 cases" || len(r.Tests) != 2 {
		t.Errorf("%+v, %v", r, err)
	}
	r, err = Parse([]byte(`{"nonce":"5f1c","passed":false}`), nonce)
	if err != nil || *r.Passed || r.Reason != "failed" {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestRefused(t *testing.T) {
	for name, text := range map[string]string{
		"empty":                 ``,
		"not JSON":              `PASSED`,
		"cut off":               `{"nonce":"5f1c","passed":true`,
		"null":                  `null`,
		"list":                  `[{"nonce":"5f1c","passed":true}]`,
		"no nonce":              `{"passed":true}`,
		"wrong nonce":           `{"nonce":"0000","passed":true}`,
		"no verdict":            `{"nonce":"5f1c"}`,
		"verdict is null":       `{"nonce":"5f1c","passed":null}`,
		"verdict is text":       `{"nonce":"5f1c","passed":"true"}`,
		"unknown field":         `{"nonce":"5f1c","passed":true,"score":1}`,
		"two reports":           `{"nonce":"5f1c","passed":true}{"nonce":"5f1c","passed":true}`,
		"passed with a failure": `{"nonce":"5f1c","passed":true,"tests":{"a":"failed"}}`,
		"unknown test result":   `{"nonce":"5f1c","passed":true,"tests":{"a":"ok"}}`,
		"reason is a sentence":  `{"nonce":"5f1c","passed":true,"reason":"It is fine."}`,
		"more than the limit":   `{"nonce":"5f1c","passed":true,"detail":"` + strings.Repeat("a", MaxBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if r, err := Parse([]byte(text), nonce); err == nil {
				t.Errorf("accepted: %+v", r)
			}
		})
	}
	if _, err := Parse([]byte(`{"nonce":"","passed":true}`), ""); err == nil {
		t.Error("accepted a report although the attempt has no nonce")
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"a\n\tb  c":           "a b c",
		"\x1b[2Jred\x07":      "[2Jred",
		"\u202eright":         "right",
		"bad \xff byte":       "bad byte",
		"0123456789 and more": "0123456789…",
	} {
		if got := Clean(in, 10); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Whatever the grader writes, the parser must not crash, and it must not find a pass without the nonce.
func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"nonce":"5f1c","passed":true}`))
	f.Add([]byte(`{"nonce":"5f1c","passed":false,"tests":{"a":"failed"}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := Parse(data, nonce)
		if (r == nil) == (err == nil) {
			t.Fatalf("%v and %v", r, err)
		}
		if r != nil && (r.Nonce != nonce || r.Passed == nil) {
			t.Fatalf("accepted %q", data)
		}
	})
}
