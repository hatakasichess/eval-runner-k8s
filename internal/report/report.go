// Package report checks what a grader says about a solution.
package report

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// MaxBytes is the most that a report may have.
const MaxBytes = 512 << 10

const maxDetail = 500

// Report is the file that the grader writes.
type Report struct {
	// Nonce repeats the environment variable EVAL_NONCE. Only the container of the grader gets it, so a file
	// that the solution made and a careless grader passed on is not accepted.
	Nonce string `json:"nonce"`
	// Passed is the verdict. A report without it is broken, not a "no".
	Passed *bool `json:"passed"`
	// Reason is a short code such as wrong-answer.
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Tests has the result of each test: passed, failed or skipped.
	Tests map[string]string `json:"tests,omitempty"`
}

var reasonRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// Parse accepts a report only if all of it makes sense.
func Parse(data []byte, nonce string) (*Report, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("the report has more than %d bytes", MaxBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var r Report
	if err := decoder.Decode(&r); err != nil {
		return nil, fmt.Errorf("the report is not valid: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is something after the report")
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(r.Nonce), []byte(nonce)) != 1 {
		return nil, errors.New("the report does not have the nonce of this attempt")
	}
	if r.Passed == nil {
		return nil, errors.New("the report does not say if the solution passed")
	}
	if r.Reason == "" {
		r.Reason = map[bool]string{true: "passed", false: "failed"}[*r.Passed]
	}
	if !reasonRule.MatchString(r.Reason) {
		return nil, fmt.Errorf("the reason %.60q is not a short code", r.Reason)
	}
	for name, result := range r.Tests {
		switch result {
		case "passed", "skipped":
		case "failed":
			if *r.Passed {
				return nil, fmt.Errorf("the report says passed, but the test %.100q failed", name)
			}
		default:
			return nil, fmt.Errorf("the test %.100q has the unknown result %.40q", name, result)
		}
	}
	r.Detail = Clean(r.Detail, maxDetail)
	return &r, nil
}

// Clean makes a text safe to print in one line. It may contain words of the solution, and a terminal would
// obey the control characters in them.
func Clean(text string, limit int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		text = string(runes[:limit]) + "…"
	}
	return text
}
