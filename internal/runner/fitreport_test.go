package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// Rule 6: what a runner sends back has to fit runnerproto.MaxOutput. Problems are taken
// off the end and counted in LeftOut.
func TestFitReport(t *testing.T) {
	// A report whose JSON is under the limit fits as it is.
	small := exchange.ReportAnswer{Report: &appreport.Report{
		Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: "Disk full"}},
	}}
	out := fitReport(small, nil)
	var back exchange.ReportAnswer
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatal(err)
	}
	if back.Report == nil || len(back.Report.Problems) != 1 || back.Report.LeftOut != 0 {
		t.Errorf("small report changed: %s", out)
	}

	// A report over the limit loses problems from the end, counted in LeftOut.
	// Each problem's text is long enough that only a few fit.
	long := strings.Repeat("x", 2000)
	var problems []appreport.Problem
	for i := 0; i < 50; i++ {
		problems = append(problems, appreport.Problem{
			Key:  "0123456789abcdef",
			Text: long + string(rune('a'+i%26)),
		})
	}
	big := exchange.ReportAnswer{Report: &appreport.Report{Problems: problems}}
	out = fitReport(big, nil)
	if len(out) > runnerproto.MaxOutput {
		t.Fatalf("output is %d bytes, over %d", len(out), runnerproto.MaxOutput)
	}
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("not valid JSON: %v\n%.200s", err, out)
	}
	if back.Report == nil {
		t.Fatal("no report")
	}
	kept := len(back.Report.Problems)
	if kept == 0 || kept >= 50 {
		t.Errorf("kept %d problems, want some but not all", kept)
	}
	if back.Report.LeftOut != 50-kept {
		t.Errorf("LeftOut %d, want %d", back.Report.LeftOut, 50-kept)
	}
	// The problems kept are the first ones; the ones taken off are from the end.
	if back.Report.Problems[0].Text != problems[0].Text {
		t.Errorf("first problem changed: %q", back.Report.Problems[0].Text)
	}

	// A problem answer (no report) is short and fits as it is.
	problem := exchange.ReportAnswer{Problem: "it answered HTTP 401"}
	out = fitReport(problem, nil)
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatal(err)
	}
	if back.Problem != "it answered HTTP 401" {
		t.Errorf("problem changed: %q", back.Problem)
	}

	// Masking makes the output shorter, so the fit accounts for it: a report whose
	// raw JSON is over the limit but whose masked JSON fits keeps all its problems.
	secret := "hunter2hunter2"
	masked := exchange.ReportAnswer{Report: &appreport.Report{
		Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: secret + " " + long}},
	}}
	out = fitReport(masked, map[string]string{"key": secret})
	// fitReport returns the JSON masked the way it travels. What matters is that the
	// masked output fits, so no problem was taken off.
	var maskedBack exchange.ReportAnswer
	if err := json.Unmarshal([]byte(out), &maskedBack); err != nil {
		t.Fatal(err)
	}
	if maskedBack.Report == nil {
		t.Fatalf("no report in: %.200s", out)
	}
	if len(maskedBack.Report.Problems) != 1 || maskedBack.Report.LeftOut != 0 {
		t.Errorf("masked report lost problems: %d problems, LeftOut %d", len(maskedBack.Report.Problems), maskedBack.Report.LeftOut)
	}
	if strings.Contains(out, secret) {
		t.Errorf("secret left in the output: %.200s", out)
	}
}

// The report a runner sends back survives the masking it passes through. fitReport masks
// each value by itself, and the exact mask and Sanitize that execute.go applies afterwards
// change nothing more: a text that ends like the start of a credential can't swallow the
// quotes after it, and no secret's value can be a field's name.
func TestFitReportSurvivesMasking(t *testing.T) {
	const secret = "hunter2hunter2"
	res := exchange.ReportAnswer{
		Report: &appreport.Report{
			Problems: []appreport.Problem{
				{Key: "0123456789abcdef", Text: "Disk full", Link: "https://example.org/x"},
				{Key: "fedcba9876543210", Text: "password is " + secret},
				{Key: "aaaabbbbccccdddd", Text: "Wrong password:"},
				{Key: "bbbbccccddddeeee", Text: "Missing api_key="},
				{Key: "ccccddddeeeeffff", Text: "bad token:"},
				{Key: "ddddffff00001111", Text: "token='"},
				{Key: "eeeeffff00001111", Text: `password: ab"cd`},
				{Key: "ffff00001111aaaa", Text: "-----BEGIN PRIVATE KEY-----"},
			},
			LeftOut: 3,
			Unread:  1,
		},
		LatencyMS: 42,
	}
	// The path out of the runner: fitReport, then execute.go's exact mask and Sanitize,
	// as the hub applies them again.
	out := fitReport(res, map[string]string{"key": secret})
	for range 2 {
		out = runnerproto.Call{Values: map[string]string{"key": secret}}.Mask(out)
		result := runnerproto.Result{Output: out}
		result.Sanitize()
		out = result.Output
	}

	var back exchange.ReportAnswer
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("not valid JSON after masking: %v\n%.400s", err, out)
	}
	if back.Report == nil || len(back.Report.Problems) != len(res.Report.Problems) {
		t.Fatalf("report: %+v", back.Report)
	}
	for i, p := range back.Report.Problems {
		if p.Key != res.Report.Problems[i].Key {
			t.Errorf("problem %d key %q, want %q", i, p.Key, res.Report.Problems[i].Key)
		}
		if strings.Contains(p.Text, secret) || strings.Contains(p.Link, secret) {
			t.Errorf("problem %d leaked the secret: %+v", i, p)
		}
	}
	if back.Report.LeftOut != 3 || back.Report.Unread != 1 || back.LatencyMS != 42 {
		t.Errorf("counts or latency: %+v", back)
	}
	if back.Report.Problems[0].Link != "https://example.org/x" {
		t.Errorf("clean link lost: %q", back.Report.Problems[0].Link)
	}
	if strings.Contains(out, secret) {
		t.Errorf("secret in output: %.400s", out)
	}
}

// A secret's value can be any text of 8 characters or more, so a field's name must be
// shorter than that: masked as one text, a value equal to a field's name would rename it
// and the report would decode with its problems gone.
func TestFitReportFieldNamesAreShorterThanASecret(t *testing.T) {
	values := map[string]string{"word": "problems", "other": "latencyMs"}
	res := exchange.ReportAnswer{
		Report: &appreport.Report{
			Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: "Disk full"}},
		},
		LatencyMS: 42,
	}
	out := fitReport(res, values)
	out = runnerproto.Call{Values: values}.Mask(out)
	result := runnerproto.Result{Output: out}
	result.Sanitize()

	var back exchange.ReportAnswer
	if err := json.Unmarshal([]byte(result.Output), &back); err != nil {
		t.Fatalf("not valid JSON after masking: %v\n%.400s", err, result.Output)
	}
	if back.Report == nil || len(back.Report.Problems) != 1 || back.Report.Problems[0].Key != "0123456789abcdef" {
		t.Errorf("report lost its problems to masking: %+v", back.Report)
	}
	if back.LatencyMS != 42 {
		t.Errorf("latency lost to masking: %d", back.LatencyMS)
	}
}
