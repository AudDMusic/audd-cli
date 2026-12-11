package streamstore

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AudDMusic/audd-cli/internal/store"
)

// olderAddPlay is the statement every audd before 0.2.0 stores a play with.
// Its ts reads AudD's UTC time as UTC+3, so it is three hours early.
const olderAddPlay = `INSERT OR IGNORE INTO plays
		(radio_id, ts, play_length, artist, title, album, label, release_date, isrc, upc, song_link, score, raw, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// openOlder opens a store the way an audd before 0.2.0 has it open.
func openOlder(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := store.Open(path, migrations[:2])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// olderAdd stores a play as an older audd does. p.Timestamp is the time
// AudD sent, which the older program reads three hours early.
func olderAdd(t *testing.T, db *sql.DB, p Play) {
	t.Helper()
	_, err := db.Exec(olderAddPlay, p.RadioID, p.Timestamp.Add(-3*time.Hour).Unix(), p.PlayLength, p.Artist, p.Title,
		p.Album, p.Label, p.ReleaseDate, p.ISRC, p.UPC, p.SongLink, p.Score, string(p.Raw), 1234)
	if err != nil {
		t.Fatal(err)
	}
}

func fullPlay(radio int, at time.Time, title string) Play {
	return Play{RadioID: radio, Timestamp: at, PlayLength: 180, Artist: "Artist", Title: title, Album: "Album",
		Label: "Label", ReleaseDate: "2020-01-02", ISRC: "GBAYE0601498", UPC: "00602537518357",
		SongLink: "https://lis.tn/song", Score: 97, Raw: []byte(`{"artist":"Artist","title":"` + title + `"}`)}
}

// stored returns every play of the store, oldest first (by stream within a
// second).
func stored(t *testing.T, s *Store) []Play {
	t.Helper()
	plays, err := s.History(nil, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(plays, func(i, j int) bool {
		if a, b := plays[i].Timestamp, plays[j].Timestamp; !a.Equal(b) {
			return a.Before(b)
		}
		return plays[i].RadioID < plays[j].RadioID
	})
	return plays
}

func wantStored(t *testing.T, s *Store, want ...Play) {
	t.Helper()
	got := stored(t, s)
	if reflect.DeepEqual(got, want) {
		return
	}
	brief := func(plays []Play) (out []string) {
		for _, p := range plays {
			out = append(out, fmt.Sprintf("stream %d %s %q", p.RadioID, p.Timestamp.Format(time.RFC3339), p.Title))
		}
		return out
	}
	if g, w := brief(got), brief(want); !reflect.DeepEqual(g, w) {
		t.Fatalf("the store holds\n  %s\nwant\n  %s", strings.Join(g, "\n  "), strings.Join(w, "\n  "))
	}
	t.Fatalf("the store holds\n  %+v\nwant\n  %+v", got, want)
}

// An audd from before 0.2.0 that is still running after the update (a
// recorder nobody restarted, a now-playing page left open) keeps storing
// plays the older way. The store puts them at the time AudD sent.
func TestPlaysFromAnOlderProgramAreStoredAtTheTimeAudDSent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.db")
	older := openOlder(t, path)
	sent := time.Date(2026, 11, 24, 19, 10, 11, 0, time.UTC)
	first := fullPlay(1, sent, "Before the update")
	olderAdd(t, older, first)

	// The update: this program opens the store the older one still has open.
	s, err := OpenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	wantStored(t, s, first)

	second := fullPlay(1, sent.Add(4*time.Minute), "After the update")
	olderAdd(t, older, second)
	wantStored(t, s, first, second)

	// AudD sends the play again (a backfill after a reconnect), to the
	// older program and to this one: it is the same play.
	olderAdd(t, older, second)
	if ins, err := s.AddPlay(second); err != nil || ins {
		t.Fatalf("this program stored the play again: %v %v", ins, err)
	}
	wantStored(t, s, first, second)

	// A play this program stored first is the same play to the older one.
	third := fullPlay(1, sent.Add(8*time.Minute), "Stored by this program first")
	if ins, err := s.AddPlay(third); err != nil || !ins {
		t.Fatalf("this program's own play: %v %v", ins, err)
	}
	olderAdd(t, older, third)
	wantStored(t, s, first, second, third)

	// The same second on another stream is another play.
	other := fullPlay(2, third.Timestamp, "Another stream")
	olderAdd(t, older, other)
	wantStored(t, s, first, second, third, other)
}

// Two plays of a stream exactly three hours apart are both kept, whichever
// program stores them and in whichever order.
func TestOlderProgramPlaysThreeHoursApart(t *testing.T) {
	sent := time.Date(2026, 11, 24, 19, 0, 0, 0, time.UTC)
	early, late := fullPlay(1, sent, "Early"), fullPlay(1, sent.Add(3*time.Hour), "Late")
	for name, add := range map[string]func(t *testing.T, s *Store, older *sql.DB){
		"this program then the older one": func(t *testing.T, s *Store, older *sql.DB) {
			if _, err := s.AddPlay(early); err != nil {
				t.Fatal(err)
			}
			olderAdd(t, older, late)
		},
		"the older one then this program": func(t *testing.T, s *Store, older *sql.DB) {
			olderAdd(t, older, late)
			if ins, err := s.AddPlay(early); err != nil || !ins {
				t.Fatalf("this program's play: %v %v", ins, err)
			}
		},
		"the older one, early first": func(t *testing.T, s *Store, older *sql.DB) {
			olderAdd(t, older, early)
			olderAdd(t, older, late)
		},
		"the older one, late first": func(t *testing.T, s *Store, older *sql.DB) {
			olderAdd(t, older, late)
			olderAdd(t, older, early)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "streams.db")
			older := openOlder(t, path)
			s, err := OpenPath(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			add(t, s, older)
			wantStored(t, s, early, late)
		})
	}
}

// The migration leaves plays from before 2026-10-12 where they are, when
// AudD's times were UTC+3, and so does the store for an older program.
func TestOlderProgramPlaysBeforeTheChangeStay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.db")
	s, err := OpenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// An older audd started after the update (another copy on PATH).
	older := openOlder(t, path)
	at := time.Date(2026, 10, 11, 20, 0, 0, 0, time.UTC)
	p := fullPlay(1, at.Add(3*time.Hour), "Before the change")
	olderAdd(t, older, p)
	p.Timestamp = at
	wantStored(t, s, p)

	first := fullPlay(1, time.Date(2026, 10, 12, 3, 0, 0, 0, time.UTC), "From the change on")
	olderAdd(t, older, first)
	wantStored(t, s, p, first)
}

// This program's own plays are stored at the time it gives, and it is told
// whether a play was new.
func TestAddPlayKeepsItsTime(t *testing.T) {
	s := openTemp(t)
	p := fullPlay(1, time.Date(2026, 11, 24, 19, 10, 11, 0, time.UTC), "Song")
	if ins, err := s.AddPlay(p); err != nil || !ins {
		t.Fatalf("first: %v %v", ins, err)
	}
	if ins, err := s.AddPlay(p); err != nil || ins {
		t.Fatalf("again: %v %v", ins, err)
	}
	wantStored(t, s, p)
}

// An older program and this one store the same plays at the same moment:
// each play is kept once.
func TestOlderAndCurrentProgramsWriteTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.db")
	older := openOlder(t, path)
	s, err := OpenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sent := time.Date(2026, 11, 24, 19, 0, 0, 0, time.UTC)
	const n = 100
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			at := sent.Add(time.Duration(i) * time.Second)
			if _, err := older.Exec(olderAddPlay, 1, at.Add(-3*time.Hour).Unix(), 0, "A", "S", "", "", "", "", "", "", 0, "", 0); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			if _, err := s.AddPlay(play(1, sent.Add(time.Duration(i)*time.Second), "A", "S", "", 0)); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	plays := stored(t, s)
	if len(plays) != n {
		t.Fatalf("%d plays stored, want %d", len(plays), n)
	}
	for i, p := range plays {
		if want := sent.Add(time.Duration(i) * time.Second); !p.Timestamp.Equal(want) {
			t.Fatalf("play %d is at %s, want %s", i, p.Timestamp, want)
		}
	}
}

// An older audd marked a stream complete from the oldest recent result it
// fetched, which it read three hours early. The migration moves the start
// of such a period with the play it came from, so a gap in the recording
// ends where the recording resumed.
func TestMigrationMovesTheStartOfABackfilledPeriod(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.db")
	db := openOlder(t, path)
	// Older programs record periods with the same statements.
	older := &Store{db: db, path: path, Now: time.Now}
	day := func(h, m int) time.Time { return time.Date(2026, 11, 24, h, m, 0, 0, time.UTC) }
	cover := func(from, to time.Time, radio int) {
		t.Helper()
		if err := older.Cover(from, to, radio); err != nil {
			t.Fatal(err)
		}
	}

	// Stream 1 was recorded from 08:00 until the recorder stopped at 10:00.
	cover(day(8, 0), day(10, 0), 1)
	olderAdd(t, db, fullPlay(1, day(9, 50), "Before the outage"))
	// The recorder started again at 20:00. AudD's recent results reached
	// back to 18:30, which the older program read as 15:30.
	for _, m := range []int{30, 40, 50} {
		olderAdd(t, db, fullPlay(1, day(18, m), fmt.Sprintf("Backfilled %d", m)))
	}
	cover(day(15, 30), day(20, 0), 1)
	cover(day(20, 0), day(21, 0), 1)

	// Stream 2 had no recent results: its period starts when the recorder
	// connected, at 12:00. It stays there, also with a play exactly three
	// hours later: the plays in between show it was being recorded.
	cover(day(12, 0), day(21, 0), 2)
	olderAdd(t, db, fullPlay(2, day(13, 0), "Recorded live"))
	olderAdd(t, db, fullPlay(2, day(15, 0), "Three hours after the start"))

	// Stream 3 was connected before 2026-10-12, when the older program read
	// AudD's times right, and its first song came three hours later.
	early := time.Date(2026, 10, 11, 17, 0, 0, 0, time.UTC)
	cover(early, early.Add(4*time.Hour), 3)
	olderAdd(t, db, fullPlay(3, early.Add(6*time.Hour), "Three hours after the start"))

	// Stream 5 was connected at 06:00 and had no songs. Another stream's
	// play three hours later says nothing about it.
	cover(day(6, 0), day(7, 0), 5)
	olderAdd(t, db, fullPlay(1, day(9, 0), "On stream 1"))

	// Stream 4's period ends before the play its start came from (a clock
	// that was hours behind): it shrinks to its end and stays a period.
	cover(day(15, 30), day(16, 0), 4)
	olderAdd(t, db, fullPlay(4, day(18, 30), "Backfilled"))

	s, err := OpenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Now = func() time.Time { return day(21, 0) }
	gaps, err := s.Gaps(day(8, 0), 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Gap{{From: day(10, 0), To: day(18, 30)}}; !reflect.DeepEqual(gaps, want) {
		t.Fatalf("gaps of stream 1: %+v, want %+v", gaps, want)
	}
	periods := func(radio int) (out []string) {
		t.Helper()
		rows, err := s.db.Query(`SELECT from_ts, to_ts FROM recorded WHERE radio_id = ? ORDER BY from_ts`, radio)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var f, to int64
			if err := rows.Scan(&f, &to); err != nil {
				t.Fatal(err)
			}
			out = append(out, time.Unix(f, 0).UTC().Format("01-02 15:04")+" to "+time.Unix(to, 0).UTC().Format("15:04"))
		}
		return out
	}
	for radio, want := range map[int]string{
		1: "11-24 08:00 to 10:00, 11-24 18:30 to 21:00",
		2: "11-24 12:00 to 21:00",
		3: "10-11 17:00 to 21:00",
		4: "11-24 16:00 to 16:00",
		5: "11-24 06:00 to 07:00",
	} {
		if got := strings.Join(periods(radio), ", "); got != want {
			t.Errorf("recorded periods of stream %d: %s, want %s", radio, got, want)
		}
	}
}

// A period this version recorded starts at a play, the oldest recent
// result. It stays where it is, also with a play exactly three hours later.
func TestMigrationLeavesPeriodsOfThisVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.db")
	db, err := store.Open(path, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 24, 18, 30, 0, 0, time.UTC)
	for _, at := range []time.Time{from, from.Add(3 * time.Hour)} {
		if _, err := db.Exec(`INSERT INTO plays (radio_id, ts, artist, title, recorded_at) VALUES (1, ?, 'A', 'T', 0)`, at.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO recorded (radio_id, from_ts, to_ts) VALUES (1, ?, ?)`, from.Unix(), from.Add(4*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := OpenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got int64
	if err := s.db.QueryRow(`SELECT from_ts FROM recorded`).Scan(&got); err != nil || got != from.Unix() {
		t.Fatalf("the period starts at %s, want %s (%v)", time.Unix(got, 0).UTC(), from, err)
	}
}
