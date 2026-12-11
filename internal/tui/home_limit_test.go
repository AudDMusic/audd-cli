package tui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AudDMusic/audd-cli/internal/app"
)

// usedUpReply is what audd jobs resume answers when nothing is left of the
// job's --max-requests.
func usedUpReply(needs string) string {
	return `{"schema_version":1,"error":{"code":"max_requests_reached","message":"job k3x9 has used the 3 requests its --max-requests allows` + needs +
		`","hint":"audd jobs resume k3x9 --max-requests N","retryable":false}}` + "\n"
}

// sentResumes are the resumes that ran for real (not as a dry run).
func sentResumes(f *fakeRun) []string {
	var out []string
	for _, line := range f.commands() {
		if strings.HasPrefix(line, "jobs resume") && !strings.Contains(line, "--dry-run") {
			out = append(out, line)
		}
	}
	return out
}

// Resuming a job that has used up its --max-requests cannot send
// anything: a dialog offers the requests the files left need as the new
// limit, and yes runs the resume with it.
func TestResumeWithUsedUpLimitOffersANewOne(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --retry-failed --dry-run", "", usedUpReply("; what is left needs 1 more"), 6)
	f.reply("jobs resume k3x9 --retry-failed --dry-run --max-requests",
		`{"schema_version":1,"dry_run":true,"input":null,"job_id":"k3x9","endpoint":"standard","plan":{"files":1,"cached_files":0,"requests":1,"approximate":false,"cost_usd":0.005}}`+"\n", "", 0)
	var mu sync.Mutex
	var sent []string
	f.on("jobs resume k3x9 --retry-failed --max-requests", func(args []string, io RunIO) int {
		mu.Lock()
		sent = args
		mu.Unlock()
		io.Stdout.Write([]byte(`{"schema_version":1,"type":"result","job_id":"k3x9","index":2,"input":"/music/c.mp3","status":"matched","result":{"artist":"Portishead","title":"Roads"}}` + "\n" +
			`{"schema_version":1,"type":"summary","job_id":"k3x9","recognized":3,"no_match":0,"failed":0,"requests_spent_this_run":1}` + "\n"))
		return 0
	})
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	v := drive(t, h, 120, 40, "Warriors", key("tab"), "k3x9", key("down"), key("enter"), "Retry 1 file", key("tab"), key("right"), key("enter"),
		// The dialog: the question, why, what it costs, and the command.
		"Retry the failed files of job k3x9, allowing 1 more request?",
		"Job k3x9 has used the 3 requests its --max-requests allows.",
		"Plan: 1 file, 1 request ($0.005 at $5 per 1,000 requests, the Indie plan rate).",
		"$ audd jobs resume k3x9 --retry-failed --max-requests 1",
		key("right"), key("enter"), "Job k3x9: 3 recognized")
	mu.Lock()
	line := strings.Join(sent, " ")
	mu.Unlock()
	if !strings.HasPrefix(line, "jobs resume k3x9 --retry-failed --max-requests 1 ") {
		t.Fatalf("the resume that ran: %q\n%s", line, v)
	}
	if !strings.Contains(v, "Portishead — Roads") {
		t.Fatalf("results:\n%s", v)
	}
}

// Cancel in that dialog sends nothing.
func TestResumeWithUsedUpLimitCancelled(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --retry-failed --dry-run", "", usedUpReply("; what is left needs 1 more"), 6)
	f.reply("jobs resume k3x9 --retry-failed --dry-run --max-requests",
		`{"schema_version":1,"dry_run":true,"input":null,"job_id":"k3x9","endpoint":"standard","plan":{"files":1,"cached_files":0,"requests":1,"approximate":false,"cost_usd":0.005}}`+"\n", "", 0)
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	drive(t, h, 120, 40, "Warriors", key("tab"), "k3x9", key("down"), key("enter"), "Retry 1 file", key("tab"), key("right"), key("enter"),
		"allowing 1 more request?", key("enter"), "Cancelled. Nothing was sent.")
	if sent := sentResumes(f); len(sent) != 0 {
		t.Fatalf("Cancel sent a resume: %q", sent)
	}
}

// The Resume button of a job with files not sent yet gets the same dialog,
// and its plan line is the one audd prints: the endpoint, cached files,
// what is approximate, and the requests left this cycle.
func TestResumeButtonWithUsedUpLimit(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --dry-run", "", usedUpReply("; what is left needs ≈ 1,240 more"), 6)
	f.reply("jobs resume k3x9 --dry-run --max-requests",
		`{"schema_version":1,"dry_run":true,"input":null,"job_id":"k3x9","endpoint":"enterprise","plan":{"files":4,"cached_files":1,"requests":1240,"approximate":true,"cost_usd":6.2,"remaining_allowance":90000}}`+"\n", "", 0)
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	d := fakeExplorerData(&fakeStreamsAPI{})
	d.Jobs = func(ctx context.Context) ([]JobRow, error) {
		return []JobRow{{ID: "k3x9", Command: []string{"audd", "recognize", "./sets", "--enterprise"}, CommandLine: []string{"recognize", "./sets", "--enterprise"},
			Created: testNow.Add(-30 * time.Minute), Total: 5, Done: 1, Pending: 4, Status: "stopped"}}, nil
	}
	old := NewExplorerData
	NewExplorerData = func(a *app.App) (ExplorerData, error) { return d, nil }
	t.Cleanup(func() { NewExplorerData = old })
	sized(h, 120, 40)
	drain(h, h.activate(), 0)
	press(h, key("tab"), key("down"), key("enter"))
	if v := h.View(); !strings.Contains(v, "[ Resume ]") {
		t.Fatalf("the job's page:\n%s", v)
	}
	press(h, key("tab"), key("right"), key("enter"))
	c := h.confirm
	if c == nil {
		t.Fatalf("no dialog:\n%s", h.View())
	}
	if want := "Resume job k3x9, allowing 1,240 more requests?"; c.question != want {
		t.Fatalf("question %q, want %q", c.question, want)
	}
	wantNotes := []string{
		"Job k3x9 has used the 3 requests its --max-requests allows.",
		"Plan: 4 files, ≈ 1,240 requests (≈ $6.20 at $5 per 1,000 requests, the Indie plan rate) on the enterprise endpoint; 1 already cached (free); approximate, since some lengths are unknown or estimated from file sizes; 90,000 requests left this cycle.",
	}
	if !slices.Equal(c.notes, wantNotes) {
		t.Fatalf("notes:\n%q\nwant:\n%q", c.notes, wantNotes)
	}
	if want := "audd jobs resume k3x9 --max-requests 1240"; c.command != want || c.action != "Resume" {
		t.Fatalf("command %q (want %q), button %q", c.command, want, c.action)
	}
	if sent := sentResumes(f); len(sent) != 0 {
		t.Fatalf("sent before yes: %q", sent)
	}
}

// When what the files left need is not known, the limit is a number to
// choose on the command line, and the line above the key hints says so.
func TestResumeWithUsedUpLimitAndUnknownNeed(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --retry-failed --dry-run", "", usedUpReply(""), 6)
	f.reply("jobs resume k3x9 --retry-failed --dry-run --max-requests",
		`{"schema_version":1,"dry_run":true,"input":null,"job_id":"k3x9","endpoint":"enterprise","plan":{"files":1,"cached_files":0,"requests":null,"approximate":false,"cost_usd":null,"unbounded":true,"unknown_length_files":1,"max_requests":1073741824}}`+"\n", "", 0)
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	drive(t, h, 120, 40, "Warriors", key("tab"), "k3x9", key("down"), key("enter"), "Retry 1 file", key("tab"), key("right"), key("enter"),
		"Job k3x9 has used the 3 requests its --max-requests allows. In a terminal: audd jobs resume k3x9 --retry-failed")
	if h.confirm != nil {
		t.Fatalf("a dialog with no number to offer: %q", h.confirm.question)
	}
}

// When working out what the files left need fails, that error is shown.
func TestResumeWithUsedUpLimitWhenThePlanFails(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --retry-failed --dry-run", "", usedUpReply("; what is left needs 1 more"), 6)
	f.reply("jobs resume k3x9 --retry-failed --dry-run --max-requests", "",
		`{"schema_version":1,"error":{"code":"job_running","message":"job k3x9 is running in another audd process","hint":"","retryable":false}}`+"\n", 1)
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	drive(t, h, 120, 40, "Warriors", key("tab"), "k3x9", key("down"), key("enter"), "Retry 1 file", key("tab"), key("right"), key("enter"),
		"Job k3x9 is running in another audd process")
	if sent := sentResumes(f); len(sent) != 0 {
		t.Fatalf("sent: %q", sent)
	}
}
