package tui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/AudDMusic/audd-cli/internal/app"
	"github.com/AudDMusic/audd-cli/internal/output"
)

// column is a list column; width 0 takes the remaining space.
type column struct {
	title string
	width int
	mid   bool // shortened in the middle (URLs)
}

// row is one line of a list, with what the shared keys need.
type row struct {
	key    string            // stable identity, keeps the cursor across reloads
	cells  []string          // one per column
	search string            // lower-cased text the filter matches
	link   string            // o opens it, c copies it
	copies map[string]string // extra copy targets: "i" ISRC, "u" UPC
	detail func(st detailStyles) string
	view   *app.ResultView // the song whose cover the detail shows
	data   any             // exported with e
	hint   string          // what to do about it, in the status line
	// matches: an enterprise result's songs, a list of their own that
	// enter opens.
	matches []row
}

var matchCols = []column{{title: "Where", width: 15}, {title: "Song", width: 0}, {title: "Album", width: 24}}

// matchRows are the songs of an enterprise result, each with its own
// details and link (nil for a single song).
func matchRows(raw json.RawMessage, source string) []row {
	_, ms, single := resultSummary(raw)
	if single || len(ms) == 0 {
		return nil
	}
	rows := make([]row, 0, len(ms))
	for i, m := range ms {
		m := m
		r := newRow(fmt.Sprint(i), m.at, songLine(m.view), m.view.Album)
		r.link = m.view.SongLink
		r.copies = map[string]string{"i": m.view.ISRC, "u": m.view.UPC}
		v := m.view
		r.view = &v
		r.detail = func(st detailStyles) string {
			return st.dim.Render(source) + "\n" + st.dim.Render("At "+m.at) + "\n\n" + strings.Join(detailFields(m.view, st.key), "\n")
		}
		r.data = m.view
		rows = append(rows, r)
	}
	return rows
}

type detailStyles struct {
	title, dim, key lipgloss.Style
}

func newRow(key string, cells ...string) row {
	return row{key: key, cells: cells, search: strings.ToLower(strings.Join(cells, " "))}
}

func when(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(localZone).Format("Jan 2 15:04")
}

// --- recognition results ---

// match is one song found in a result, with its position when known.
type match struct {
	at   string
	view app.ResultView
}

// resultSummary describes any stored result: a single song, an enterprise
// result (chunks of songs), a tracklist, or no match.
func resultSummary(raw json.RawMessage) (headline string, matches []match, single bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "No match", nil, false
	}
	if strings.HasPrefix(trimmed, "{") {
		v, _, ok := ViewFromJSON(raw)
		if ok {
			return songLine(v), nil, true
		}
		// {"result": null} and similar.
		return "No match", nil, false
	}
	var arr []map[string]any
	if json.Unmarshal(raw, &arr) != nil {
		return "Unreadable result", nil, false
	}
	for _, chunk := range arr {
		songs, isChunk := chunk["songs"].([]any)
		if !isChunk {
			songs = []any{chunk}
		}
		for _, s := range songs {
			m, ok := s.(map[string]any)
			if !ok {
				continue
			}
			b, _ := json.Marshal(m)
			v, _, ok := ViewFromJSON(b)
			if !ok {
				continue
			}
			at := str(m["timecode"])
			if st := str(m["start_seconds"]); st != "" {
				at = clock(time.Duration(num(m["start_seconds"])*float64(time.Second))) + "–" +
					clock(time.Duration(num(m["end_seconds"])*float64(time.Second)))
			} else if off := str(chunk["offset"]); off != "" && isChunk {
				at = off
				if tc := str(m["timecode"]); tc != "" {
					at += " +" + tc
				}
			}
			matches = append(matches, match{at: at, view: v})
		}
	}
	switch len(matches) {
	case 0:
		return "No match", nil, false
	case 1:
		return songLine(matches[0].view), matches, false
	}
	return fmt.Sprintf("%d matches", len(matches)), matches, false
}

// singleView is the song of a single-song result, or nil.
func singleView(raw json.RawMessage) *app.ResultView {
	if _, _, single := resultSummary(raw); !single {
		return nil
	}
	v, _, _ := ViewFromJSON(raw)
	return &v
}

// resultDetail renders a stored result for the detail pane.
func resultDetail(raw json.RawMessage, st detailStyles) string {
	if _, matches, single := resultSummary(raw); single {
		v, length, _ := ViewFromJSON(raw)
		lines := detailFields(v, st.key)
		if length > 0 {
			lines = append(lines, st.key.Render(fmt.Sprintf("%-12s ", "Track length"))+clock(length))
		}
		return strings.Join(lines, "\n")
	} else if len(matches) > 0 {
		var b strings.Builder
		for _, m := range matches {
			fmt.Fprintf(&b, "%s  %s", st.dim.Render(fmt.Sprintf("%-15s", m.at)), songLine(m.view))
			if m.view.Album != "" {
				b.WriteString(st.dim.Render("  " + m.view.Album))
			}
			b.WriteByte('\n')
		}
		return strings.TrimRight(b.String(), "\n")
	}
	return st.dim.Render("No match. Recognize it again with Clip at another moment, or scan more with Enterprise.")
}

func shortSource(s string) string {
	if strings.Contains(s, "://") {
		return s
	}
	return filepath.Base(s)
}

func recentRows(items []RecentItem) []row {
	rows := make([]row, 0, len(items))
	for i, it := range items {
		head, _, _ := resultSummary(it.Result)
		v, _, _ := ViewFromJSON(it.Result)
		r := newRow(fmt.Sprintf("%d:%s", i, it.Source), when(it.At), head, v.Album, shortSource(it.Source))
		r.search += " " + strings.ToLower(it.Source+" "+v.ISRC+" "+v.UPC+" "+v.Label)
		r.link = v.SongLink
		r.copies = map[string]string{"i": v.ISRC, "u": v.UPC}
		r.view = singleView(it.Result)
		r.matches = matchRows(it.Result, it.Source)
		raw := it.Result
		r.detail = func(st detailStyles) string {
			return st.dim.Render(it.Source) + "\n\n" + resultDetail(raw, st)
		}
		r.data = it
		rows = append(rows, r)
	}
	return rows
}

var recentCols = []column{{title: "When", width: 12}, {title: "Song", width: 0}, {title: "Album", width: 24}, {title: "Source", width: 24}}

// --- jobs ---

var jobCols = []column{{title: "Job", width: 10}, {title: "Status", width: 11}, {title: "Done", width: 11}, {title: "Failed", width: 6}, {title: "Created", width: 12}, {title: "Input", width: 0, mid: true}}

func jobRows(jobs []JobRow) []row {
	rows := make([]row, 0, len(jobs))
	for _, j := range jobs {
		// What was recognized: the folder's name ("music"), or the
		// first file "and N more"; the whole command is on the job's page.
		input := j.Inputs
		if input == "" {
			input = strings.Join(j.Command, " ")
		}
		r := newRow(j.ID, j.ID, j.Status, fmt.Sprintf("%d/%d", j.Done, j.Total), fmt.Sprint(j.Failed), when(j.Created), input,
			fmt.Sprintf("%d/%d, %d failed", j.Done, j.Total, j.Failed))
		r.data = j
		j := j
		r.detail = func(st detailStyles) string {
			field := func(k, v string) string { return st.key.Render(fmt.Sprintf("%-10s", k)) + v + "\n" }
			out := st.title.Render("Job "+j.ID) + "\n\n" +
				field("Status", j.Status) +
				field("Done", fmt.Sprintf("%s of %s files, %s failed", output.Thousands(j.Done), output.Thousands(j.Total), output.Thousands(j.Failed))) +
				field("Created", when(j.Created)) +
				field("Command", j.BatchCommand())
			if len(j.Failures) > 0 {
				// Each failed file and why; whether a retry can fix it.
				out += "\n" + st.key.Render("Failed") + "\n"
				for _, f := range j.Failures {
					note := "a retry can work"
					if !f.CanRetry {
						note = "retrying won't help"
					}
					out += "  " + f.File + ": " + strings.TrimSuffix(f.Reason, ".") + " " + st.dim.Render("("+note+")") + "\n"
				}
			} else if n := j.Failed - j.RetryableFailed; n > 0 && j.FailReason != "" {
				// Say why, instead of offering a retry that fails again.
				what := "These files failed"
				if n == 1 {
					what = "This file failed"
				}
				out += "\n" + st.dim.Render(fmt.Sprintf("%s because %s; retrying won't help.", what, strings.TrimSuffix(j.FailReason, ".")))
			}
			return out
		}
		rows = append(rows, r)
	}
	return rows
}

var jobItemCols = []column{{title: "#", width: 5}, {title: "State", width: 8}, {title: "Input", width: 30}, {title: "Result", width: 0}}

func jobItemRows(items []JobItem) []row {
	rows := make([]row, 0, len(items))
	for _, it := range items {
		res := ""
		switch {
		case it.Err != "":
			res = "Error: " + capFirst(it.Err)
		case len(it.Result) > 0:
			res, _, _ = resultSummary(it.Result)
		}
		r := newRow(fmt.Sprint(it.Index), fmt.Sprint(it.Index+1), it.State, shortSource(it.Input), res)
		v, _, _ := ViewFromJSON(it.Result)
		r.link = v.SongLink
		r.copies = map[string]string{"i": v.ISRC, "u": v.UPC}
		r.view = singleView(it.Result)
		r.matches = matchRows(it.Result, it.Input)
		it := it
		r.detail = func(st detailStyles) string {
			var b strings.Builder
			b.WriteString(st.dim.Render(it.Input) + "\n" + st.key.Render("State       ") + it.State + "\n")
			if it.Err != "" {
				b.WriteString(st.key.Render("Error       ") + it.Err + "\n")
			}
			if len(it.Result) > 0 {
				b.WriteString("\n" + resultDetail(it.Result, st))
			}
			return strings.TrimRight(b.String(), "\n")
		}
		r.data = it
		rows = append(rows, r)
	}
	return rows
}

// --- streams ---

var streamCols = []column{{title: "ID", width: 4}, {title: "Health", width: 13}, {title: "Latest song"}, {title: "When", width: 17}, {title: "URL", mid: true}}

// streamColsFor is the streams list for a w-wide view: the health and
// the time keep their width; the URL, shortened in the middle, takes what
// is left once the song has room, and is left out when there is none
// (the stream's details show it).
func streamColsFor(w int) []column {
	if w >= 100 {
		return []column{{title: "ID", width: 4}, {title: "Health", width: 13}, {title: "Latest song", width: 30}, {title: "When", width: 17}, {title: "URL", mid: true}}
	}
	return []column{{title: "ID", width: 4}, {title: "Health", width: 13}, {title: "Latest song"}, {title: "When", width: 17}}
}

func streamRows(data []stationData, now time.Time) []row {
	rows := make([]row, 0, len(data))
	for _, d := range data {
		song, since := "—", ""
		var link string
		if len(d.Plays) > 0 {
			p := d.Plays[0]
			song = songLine(p.ResultView)
			since = whenShort(p, now)
			link = p.SongLink
		}
		if d.Err != nil && len(d.Plays) == 0 {
			song = "Could not read results: " + d.Err.Error()
		}
		r := newRow(fmt.Sprint(d.RadioID), fmt.Sprint(d.RadioID), d.healthShort(), song, since, d.URL)
		r.link = link
		d, song, since := d, song, since
		r.detail = func(st detailStyles) string {
			field := func(k, v string) string { return st.key.Render(fmt.Sprintf("%-10s", k)) + v + "\n" }
			out := st.title.Render(fmt.Sprintf("Stream %d", d.RadioID)) + "\n\n" +
				field("URL", d.URL) + field("Health", d.HealthText())
			if h := d.healthNext(); h != "" {
				out += field("Next step", h)
			}
			return out + field("Latest", song+"  "+st.dim.Render(since))
		}
		r.hint = d.healthHint()
		r.data = stationDoc(d, now)
		rows = append(rows, r)
	}
	return rows
}

var playCols = []column{{title: "When", width: 18}, {title: "Song", width: 0}, {title: "Album", width: 28}, {title: "Played for", width: 10}, {title: "Track length", width: 12}}

// whenShort is the "When" cell of a stream: "now · 1:23" while a song
// plays, "ended 2 min ago" for a result sent when the song ended, else the
// age of the result.
func whenShort(p Play, now time.Time) string {
	switch {
	case p.State(now) == StatePlaying:
		if p.TrackLength > 0 {
			return "now · " + clock(p.Elapsed(now)) + " / " + clock(p.TrackLength)
		}
		return "now · " + clock(p.Elapsed(now))
	case p.PlayLength > 0:
		if end, _ := p.Ended(); end.After(now) {
			return "playing"
		}
		return "ended " + agoAt(p.Ago(now), now)
	}
	return "started " + agoAt(p.Ago(now), now)
}

func playRows(plays []Play, at time.Time) []row {
	rows := make([]row, 0, len(plays))
	for _, p := range plays {
		played, length := "", ""
		if p.PlayLength > 0 {
			played = clock(p.Played())
		}
		if p.TrackLength > 0 {
			length = clock(p.TrackLength)
		}
		r := newRow(p.key(), playWhen(p, at), songLine(p.ResultView), p.Album, played, length)
		r.search += " " + strings.ToLower(p.Label+" "+p.ISRC)
		r.link = p.SongLink
		r.copies = map[string]string{"i": p.ISRC, "u": p.UPC}
		r.view = &p.ResultView
		p := p
		r.detail = func(st detailStyles) string {
			head := st.dim.Render(fmt.Sprintf("Stream %d · %s", p.RadioID, p.At.In(localZone).Format("2006-01-02 15:04:05")))
			lines := cardLines(p.ResultView, true, st.title, st.dim, st.key)
			if p.PlayLength > 0 {
				lines = append(lines, st.key.Render(fmt.Sprintf("%-12s ", "Played for"))+clock(p.Played()))
			}
			if p.TrackLength > 0 {
				lines = append(lines, st.key.Render(fmt.Sprintf("%-12s ", "Track length"))+clock(p.TrackLength))
			}
			return head + "\n\n" + strings.Join(lines, "\n")
		}
		r.data = p.JSON()
		rows = append(rows, r)
	}
	return rows
}
