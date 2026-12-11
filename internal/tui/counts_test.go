package tui

import (
	"context"
	"testing"
	"time"

	"github.com/AudDMusic/audd-cli/internal/app"
)

// A large job's page and the summary of its run write their counts with
// the digits grouped.
func TestLargeJobCountsGroupDigits(t *testing.T) {
	f := &fakeRun{}
	f.reply("jobs resume k3x9 --retry-failed --dry-run", "Plan: 568 files, 568 requests.\n", "", 0)
	f.on("jobs resume k3x9 --retry-failed --format", func(args []string, io RunIO) int {
		io.Stdout.Write([]byte(`{"schema_version":1,"type":"summary","job_id":"k3x9","recognized":248112,"no_match":1320,"failed":568,"requests_spent_this_run":568}` + "\n"))
		return 4
	})
	h := newTestHome(t, f, homeOpts{start: "recognitions"})
	d := fakeExplorerData(&fakeStreamsAPI{})
	d.Jobs = func(ctx context.Context) ([]JobRow, error) {
		return []JobRow{{ID: "k3x9", Command: []string{"audd", "recognize", "./archive"}, CommandLine: []string{"recognize", "./archive"},
			Created: testNow.Add(-30 * time.Minute), Total: 250000, Done: 249432, Failed: 568, RetryableFailed: 568, Status: "partial"}}, nil
	}
	old := NewExplorerData
	NewExplorerData = func(a *app.App) (ExplorerData, error) { return d, nil }
	t.Cleanup(func() { NewExplorerData = old })
	drive(t, h, 120, 40, "Warriors", key("tab"), "k3x9", key("down"), key("enter"),
		"249,432 of 250,000 files, 568 failed", "Retry 568 files", key("tab"), key("right"), key("enter"),
		"Retry the failed files of job k3x9?", key("right"), key("enter"),
		"Job k3x9: 248,112 recognized, 1,320 no match, 568 failed")
}
