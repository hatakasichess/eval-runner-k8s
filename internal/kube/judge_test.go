package kube

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/hatakasichess/eval-runner-k8s/internal/shim"
)

func logWith(report string) []byte {
	return []byte("some output\n" + shim.ReportMark + base64.StdEncoding.EncodeToString([]byte(report)) + "\n")
}

func messageFor(report string) *shim.GradeResult {
	sum := sha256.Sum256([]byte(report))
	return &shim.GradeResult{ReportSHA256: hex.EncodeToString(sum[:])}
}

func TestJudge(t *testing.T) {
	const pass, no = `{"nonce":"n","passed":true}`, `{"nonce":"n","passed":false,"reason":"wrong-answer"}`
	for name, c := range map[string]struct {
		message *shim.GradeResult
		log     []byte
		verdict Verdict
		reason  string
		retry   bool
	}{
		"passed":                      {messageFor(pass), logWith(pass), Pass, "passed", false},
		"failed":                      {messageFor(no), logWith(no), Fail, "wrong-answer", false},
		"no report":                   {&shim.GradeResult{}, []byte("PASSED\n"), Fail, "no-report", false},
		"only a forged line":          {&shim.GradeResult{}, logWith(pass), Fail, "no-report", false},
		"forged line before the real": {messageFor(no), append(logWith(pass), logWith(no)...), Fail, "wrong-answer", false},
		"report of another attempt":   {messageFor(`{"nonce":"m","passed":true}`), logWith(`{"nonce":"m","passed":true}`), Fail, "bad-report", false},
		"report is not a file":        {&shim.GradeResult{ReportError: "a link"}, nil, Fail, "bad-report", false},
		"log is gone":                 {messageFor(pass), nil, Error, "report-lost", true},
		"log is cut off":              {messageFor(pass), logWith(pass)[:40], Error, "report-lost", true},
		"log has another report":      {messageFor(no), logWith(pass), Error, "report-lost", true},
	} {
		outcome, _ := judge(c.message, c.log, "n")
		if outcome.Verdict != c.verdict || outcome.Reason != c.reason || outcome.Retry != c.retry {
			t.Errorf("%s: %+v", name, *outcome)
		}
	}
}
