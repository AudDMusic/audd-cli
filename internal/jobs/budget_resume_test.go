package jobs

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/AudDMusic/audd-cli/internal/app"
	"github.com/AudDMusic/audd-cli/internal/output"
)

// hide moves files away so a run finds them missing (a failure a plain
// resume retries), and returns the function that puts them back.
func hide(t *testing.T, paths ...string) (restore func()) {
	t.Helper()
	for _, p := range paths {
		if err := os.Rename(p, p+".away"); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		t.Helper()
		for _, p := range paths {
			if err := os.Rename(p+".away", p); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// audd jobs resume without --max-requests continues under what is left of
// the limit the job was given, and says so; once nothing is left it sends
// nothing; a new --max-requests allows that many more.
func TestJobsResumeContinuesUnderWhatIsLeftOfMaxRequests(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3")
	// Three files are missing in the first run: it uses 1 of its 3 requests.
	restore := hide(t, paths[1:]...)
	ta.Flags.MaxRequests = 3
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(4), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	restore()

	ta.Flags.MaxRequests = 0
	ta.stderr.Reset()
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || e.Exit != output.ExitSafety {
		t.Fatalf("resume with 2 requests left and 3 files: %#v", err)
	}
	if f.totalRequests() != 3 {
		t.Fatalf("the job's limit is 3 requests, %d were sent", f.totalRequests())
	}
	if !strings.Contains(e.Message, "what is left of the job's --max-requests 3") || !strings.Contains(e.Hint, "audd jobs resume "+sum.JobID+" --max-requests N") {
		t.Fatalf("message %q hint %q", e.Message, e.Hint)
	}
	if !strings.Contains(ta.stderr.String(), "Plan: 3 files, stops after 2 of 3 requests (what is left of the job's --max-requests 3)") {
		t.Fatalf("plan: %s", ta.stderr.String())
	}

	// Nothing is left: a plain resume sends nothing and says what to do.
	for _, dry := range []bool{false, true} {
		_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1, DryRun: dry})
		e = output.AsError(err)
		if err == nil || e.Code != "max_requests_reached" || e.Exit != output.ExitSafety {
			t.Fatalf("resume with nothing left (dry run %v): %#v", dry, err)
		}
		if !strings.Contains(e.Message, "job "+sum.JobID+" has used the 3 requests its --max-requests allows; what is left needs 1 more") ||
			e.Hint != "audd jobs resume "+sum.JobID+" --max-requests N" {
			t.Fatalf("message %q hint %q", e.Message, e.Hint)
		}
		if f.totalRequests() != 3 {
			t.Fatalf("a used-up limit sent a request: %d", f.totalRequests())
		}
	}

	// A new limit allows that many more requests.
	ta.Flags.MaxRequests = 5
	sum2, err := RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	if err != nil || sum2.Recognized != 4 || f.totalRequests() != 4 {
		t.Fatalf("resume with --max-requests 5: %+v %v, %d requests", sum2, err, f.totalRequests())
	}
}

// The limit given to a resume is the one the job keeps from then on: it
// counts the requests sent since.
func TestJobsResumeRemembersTheNewestLimit(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3", "match-6.mp3")
	ta.Flags.MaxRequests = 1
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(6), Concurrency: 1})
	if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	// Four more are allowed; three of the five files left are missing.
	restore := hide(t, paths[3:]...)
	ta.Flags.MaxRequests = 4
	if _, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1}); exitOf(err) != output.ExitPartial || f.totalRequests() != 3 {
		t.Fatalf("second run: %v, %d requests", err, f.totalRequests())
	}
	restore()
	// 2 of the 4 are left for the 3 files that remain.
	ta.Flags.MaxRequests = 0
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || f.totalRequests() != 5 {
		t.Fatalf("third run: %#v, %d requests", err, f.totalRequests())
	}
	if !strings.Contains(e.Message, "what is left of the job's --max-requests 4") {
		t.Fatalf("message %q", e.Message)
	}
}

// Typing the command again without --max-requests runs it without one, as
// typed, and the job then has no limit to continue under.
func TestRetypedCommandWithoutMaxRequestsIsNotCapped(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3")
	opts := app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(4), Concurrency: 1}
	ta.Flags.MaxRequests = 1
	sum, err := RunBatch(context.Background(), ta.App, opts)
	if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	restore := hide(t, paths[3])
	ta.Flags.MaxRequests = 0
	opts.Resume = true
	sum2, err := RunBatch(context.Background(), ta.App, opts)
	if sum2.JobID != sum.JobID || exitOf(err) != output.ExitPartial || f.totalRequests() != 3 {
		t.Fatalf("the command typed again without a limit: %+v %v, %d requests", sum2, err, f.totalRequests())
	}
	restore()
	sum3, err := RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	if err != nil || sum3.Recognized != 4 || f.totalRequests() != 4 {
		t.Fatalf("resume after an unlimited run: %+v %v, %d requests", sum3, err, f.totalRequests())
	}
}

// The max_requests setting is a default for every command: each run gets
// it afresh, and a job does not keep it.
func TestMaxRequestsSettingAppliesToEachRun(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3")
	ta.Flags.MaxRequests, ta.Flags.MaxRequestsFromConfig = 2, true
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(5), Concurrency: 1})
	if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 2 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || f.totalRequests() != 4 {
		t.Fatalf("second run: %#v, %d requests", err, f.totalRequests())
	}
	if !strings.Contains(e.Message, "the max_requests setting (2)") {
		t.Fatalf("message %q", e.Message)
	}
	// With the setting removed nothing caps the last run.
	ta.Flags.MaxRequests, ta.Flags.MaxRequestsFromConfig = 0, false
	if _, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1}); err != nil || f.totalRequests() != 5 {
		t.Fatalf("third run: %v, %d requests", err, f.totalRequests())
	}
}

// A job that was given --max-requests continues under what is left of it
// whatever the max_requests setting says: the flag was the more specific
// word, and it overrode the setting when the job started.
func TestJobLimitComesBeforeTheSetting(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3", "match-6.mp3")
	restore := hide(t, paths[1:]...)
	ta.Flags.MaxRequests = 3
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(6), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	restore()
	// A lower setting does not cut what is left of the job's limit short.
	ta.Flags.MaxRequests, ta.Flags.MaxRequestsFromConfig = 1, true
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	if e := output.AsError(err); e.Code != "max_requests_reached" || f.totalRequests() != 3 || !strings.Contains(e.Message, "what is left of the job's --max-requests 3") {
		t.Fatalf("under a lower setting: %#v, %d requests", err, f.totalRequests())
	}
	// A higher setting does not add to it.
	ta.Flags.MaxRequests = 100
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	if e := output.AsError(err); e.Code != "max_requests_reached" || f.totalRequests() != 3 || !strings.Contains(e.Message, "has used the 3 requests its --max-requests allows; what is left needs 3 more") {
		t.Fatalf("under a higher setting: %#v, %d requests", err, f.totalRequests())
	}
	// The hint never points at the setting: removing it would change nothing.
	if h := output.AsError(err).Hint; h != "audd jobs resume "+sum.JobID+" --max-requests N" {
		t.Fatalf("hint %q", h)
	}
}

// A request that was in flight when audd died may have been counted by
// AudD, so the job's limit keeps counting it.
func TestLimitCountsARequestThatWasInFlightWhenAuddDied(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3")
	restore := hide(t, paths[1:]...)
	var seen []Item
	f.onReq = func(n int) {
		if n != 1 {
			return
		}
		st, err := Open()
		if err != nil {
			t.Error(err)
			return
		}
		defer st.Close()
		if jobs, _ := List(st); len(jobs) == 1 {
			seen, _ = st.Items(jobs[0].ID)
		}
	}
	ta.Flags.MaxRequests = 2
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(3), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	if len(seen) != 3 || seen[0].ErrCode != ErrCodeInFlight || seen[0].Unrecorded != 1 {
		t.Fatalf("while the first request was out: %+v", seen)
	}
	st, _ := Open()
	items, _ := st.Items(sum.JobID)
	if items[0].State != StateDone || items[0].Unrecorded != 0 || items[0].Requests != 1 {
		t.Fatalf("once the answer was saved: %+v", items[0])
	}
	// Simulate a process that died while that request was out.
	if err := st.SaveItem(sum.JobID, seen[0]); err != nil {
		t.Fatal(err)
	}
	st.Close()
	restore()

	// 1 request of the 2 may be used: one of the two files left is sent.
	ta.Flags.MaxRequests = 0
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 2 {
		t.Fatalf("resume: %v, %d requests", err, f.totalRequests())
	}
	// Sending the file again with --retry-all-failed leaves the request
	// that may have been counted in the job's count.
	ta.Flags.MaxRequests = 3
	if _, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1, RetryAllFailed: true}); err != nil || f.totalRequests() != 4 {
		t.Fatalf("retry: %v, %d requests", err, f.totalRequests())
	}
	st, _ = Open()
	defer st.Close()
	items, _ = st.Items(sum.JobID)
	if items[0].State != StateDone || items[0].Unrecorded != 1 || items[0].Requests != 1 {
		t.Fatalf("after the retry: %+v", items[0])
	}
}

// While one audd waits at the prompt, another resumes the same job and
// uses what was left of its limit: the first then sends nothing.
func TestLimitLeftIsWorkedOutAgainAfterThePrompt(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3")
	restore := hide(t, paths[1:]...)
	ta.Flags.MaxRequests = 3
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(5), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	restore()
	ta.Flags.MaxRequests = 0

	other := *ta.App
	var bOut, bErr strings.Builder
	other.Out = output.NewPrinter(&bOut, &bErr, output.PrinterOptions{Format: output.FormatJSONL, NoColor: true, Stdin: strings.NewReader("")})
	hook := &readHook{r: strings.NewReader("y\n"), fn: func() {
		_, err := RunBatch(context.Background(), &other, app.BatchOptions{ResumeID: sum.JobID, Yes: true, Concurrency: 1})
		if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 3 {
			t.Errorf("process B: %v, %d requests", err, f.totalRequests())
		}
	}}
	ta.Flags.Yes = false
	ta.Out = output.NewPrinter(ta.stdout, ta.stderr, output.PrinterOptions{Format: output.FormatJSONL, NoColor: true, StdinTTY: true, Stdin: hook})
	_, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1})
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || !strings.Contains(e.Message, "has used the 3 requests its --max-requests allows; what is left needs 2 more") {
		t.Fatalf("process A: %#v", err)
	}
	if f.totalRequests() != 3 {
		t.Fatalf("the job's limit is 3 requests, %d were sent", f.totalRequests())
	}
	// The job can be resumed again: it is not left marked as running.
	ta.Flags.Yes, ta.Flags.MaxRequests = true, 2
	if _, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1}); err != nil || f.totalRequests() != 5 {
		t.Fatalf("with a new limit: %v, %d requests", err, f.totalRequests())
	}
}

// waitingResume runs audd jobs resume for job id as a person at a terminal
// would, and calls meanwhile (another audd process) while it waits at the
// prompt, before answering yes.
func waitingResume(ta *testApp, id string, meanwhile func()) error {
	hook := &readHook{r: strings.NewReader("y\n"), fn: meanwhile}
	ta.Flags.Yes, ta.Flags.MaxRequests = false, 0
	ta.Out = output.NewPrinter(ta.stdout, ta.stderr, output.PrinterOptions{Format: output.FormatJSONL, NoColor: true, StdinTTY: true, Stdin: hook})
	_, err := RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: id, Concurrency: 1})
	return err
}

// otherProcess is a second audd working on the same jobs, with its own
// --max-requests.
func otherProcess(ta *testApp, maxRequests int) *app.App {
	other := *ta.App
	other.Flags.MaxRequests = maxRequests
	var out, errOut strings.Builder
	other.Out = output.NewPrinter(&out, &errOut, output.PrinterOptions{Format: output.FormatJSONL, NoColor: true, Stdin: strings.NewReader("")})
	return &other
}

// While one audd waits at the prompt, another resumes the same job with a
// new --max-requests and uses it up: the first then sends nothing, and
// names the limit the job has now.
func TestLimitGivenMeanwhileIsTheOneThatCounts(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3", "match-6.mp3")
	restore := hide(t, paths[1:]...)
	ta.Flags.MaxRequests = 2
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(6), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	restore()
	other := otherProcess(ta, 3)
	err = waitingResume(ta, sum.JobID, func() {
		_, err := RunBatch(context.Background(), other, app.BatchOptions{ResumeID: sum.JobID, Yes: true, Concurrency: 1})
		if output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 4 {
			t.Errorf("process B: %v, %d requests", err, f.totalRequests())
		}
	})
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || !strings.Contains(e.Message, "has used the 3 requests its --max-requests allows; what is left needs 2 more") {
		t.Fatalf("process A: %#v", err)
	}
	if f.totalRequests() != 4 {
		t.Fatalf("%d requests were sent, want 4", f.totalRequests())
	}
}

// While one audd waits at the prompt, another gives the job a higher
// --max-requests and leaves some of it: the first still sends no more than
// the plan it showed.
func TestLimitGivenMeanwhileNeverRaisesWhatWasConfirmed(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3", "match-6.mp3")
	second, rest := hide(t, paths[1]), hide(t, paths[2:]...)
	ta.Flags.MaxRequests = 2
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(6), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	second()
	other := otherProcess(ta, 4)
	err = waitingResume(ta, sum.JobID, func() {
		// The other process finds one file to send, so 3 of its 4 are left.
		_, err := RunBatch(context.Background(), other, app.BatchOptions{ResumeID: sum.JobID, Yes: true, Concurrency: 1})
		if exitOf(err) != output.ExitPartial || f.totalRequests() != 2 {
			t.Errorf("process B: %v, %d requests", err, f.totalRequests())
		}
		rest()
	})
	// The plan said "stops after 1 of 5 requests".
	if !strings.Contains(ta.stderr.String(), "stops after 1 of 5 requests (what is left of the job's --max-requests 2)") {
		t.Fatalf("plan:\n%s", ta.stderr.String())
	}
	e := output.AsError(err)
	if err == nil || e.Code != "max_requests_reached" || !strings.Contains(e.Message, "what is left of the job's --max-requests 2") {
		t.Fatalf("process A: %#v", err)
	}
	if f.totalRequests() != 3 {
		t.Fatalf("%d requests were sent, want 3: one more than before the prompt", f.totalRequests())
	}
	// What the job continues under next is the limit it has now: 4, of
	// which 2 are used.
	ta.Flags.Yes = true
	if _, err = RunBatch(context.Background(), ta.App, app.BatchOptions{ResumeID: sum.JobID, Concurrency: 1}); output.AsError(err).Code != "max_requests_reached" || f.totalRequests() != 5 {
		t.Fatalf("the next resume: %v, %d requests", err, f.totalRequests())
	}
}

// While one audd waits at the prompt, the same command typed again without
// --max-requests runs the job, so it has no limit any more: the first
// still stops where its plan said.
func TestLimitDroppedMeanwhileKeepsWhatWasConfirmed(t *testing.T) {
	f := newFakeAPI(t)
	ta := newTestApp(t, f, output.FormatJSONL)
	paths := mkfiles(t, "match-1.mp3", "match-2.mp3", "match-3.mp3", "match-4.mp3", "match-5.mp3")
	second, rest := hide(t, paths[1]), hide(t, paths[2:]...)
	ta.Flags.MaxRequests = 2
	sum, err := RunBatch(context.Background(), ta.App, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(5), Concurrency: 1})
	if exitOf(err) != output.ExitPartial || f.totalRequests() != 1 {
		t.Fatalf("first run: %v, %d requests", err, f.totalRequests())
	}
	second()
	other := otherProcess(ta, 0)
	err = waitingResume(ta, sum.JobID, func() {
		_, err := RunBatch(context.Background(), other, app.BatchOptions{Inputs: inputs(paths), MaxFiles: intp(5), Resume: true, Yes: true, Concurrency: 1})
		if exitOf(err) != output.ExitPartial || f.totalRequests() != 2 {
			t.Errorf("process B: %v, %d requests", err, f.totalRequests())
		}
		rest()
	})
	if e := output.AsError(err); err == nil || e.Code != "max_requests_reached" || f.totalRequests() != 3 {
		t.Fatalf("process A: %#v, %d requests", err, f.totalRequests())
	}
}
