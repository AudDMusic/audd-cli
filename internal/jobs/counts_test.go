package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/AudDMusic/audd-cli/internal/app"
	"github.com/AudDMusic/audd-cli/internal/output"
)

// Large batches write their counts with the digits grouped: in the plan,
// in what is left of a job, and in the summary. A flag to copy stays as it
// is typed.
func TestLargeBatchCountsGroupDigits(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatTable)
	names := make([]string, 1200)
	for i := range names {
		names[i] = fmt.Sprintf("match-%04d.mp3", i)
		if i >= 1100 {
			names[i] = fmt.Sprintf("bad-%04d.mp3", i)
		}
	}
	paths := mkfiles(t, names...)

	_, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(1000), Yes: true})
	if e := output.AsError(err); e.Code != "max_files_exceeded" || e.Message != "found 1,200 files, more than --max-files 1000" || !strings.HasPrefix(e.Hint, "pass --max-files 1200 ") {
		t.Fatalf("over --max-files: %#v", err)
	}

	opts := app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(1200), Yes: true, Concurrency: 8}
	ta.Flags.MaxRequests = 1
	sum, err := RunBatch(context.Background(), ta.App, opts)
	if e := output.AsError(err); e.Code != "max_requests_reached" || !strings.Contains(e.Message, " (1,199 of 1,200 files not done yet; job "+sum.JobID+")") {
		t.Fatalf("first run: %#v", err)
	}
	if want := "Plan: 1,200 files, stops after 1 of 1,200 requests (--max-requests 1), at most $0.005"; !strings.Contains(ta.stderr.String(), want) {
		t.Fatalf("missing %q:\n%s", want, ta.stderr.String())
	}

	// The same command again, where nobody can answer the question.
	ta.Flags.MaxRequests = 0
	_, err = RunBatch(context.Background(), ta.App, opts)
	if e := output.AsError(err); e.Code != "resume_available" || !strings.Contains(e.Message, "has 1,199 of 1,200 files left") {
		t.Fatalf("the same command again: %#v", err)
	}

	ta.stderr.Reset()
	ta.Flags.MaxRequests = 5000
	opts.Resume = true
	_, err = RunBatch(context.Background(), ta.App, opts)
	if e := output.AsError(err); e.Code != "partial_failure" || e.Message != "100 of 1,200 files failed" {
		t.Fatalf("the resume: %#v", err)
	}
	for _, want := range []string{
		"Plan: 1,199 files, 1,199 requests ($5.995 at $5 per 1,000 requests, the Indie plan rate)",
		"Resuming job " + sum.JobID + ": 1,199 of 1,200 files left.",
		"Job " + sum.JobID + ": 1,100 recognized, 0 no match, 100 failed, 0 cached; 1,199 requests sent (up to 1,199 billed) in this run",
	} {
		if !strings.Contains(ta.stderr.String(), want) {
			t.Fatalf("missing %q:\n%s", want, tail(ta.stderr.String(), 1500))
		}
	}
}

// tail is the end of s, for failure messages.
func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
