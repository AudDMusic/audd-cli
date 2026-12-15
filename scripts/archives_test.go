package scripts

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestSnapshotArchives checks what makes a release archive the same bytes on
// every run of the release job: each file inside carries the commit's time
// and, in a tar, the owner root, not the time and user of the checkout. It
// runs after `goreleaser release --snapshot --clean --skip=sign,sbom` has
// filled dist/.
func TestSnapshotArchives(t *testing.T) {
	dist := filepath.Join("..", "dist")
	meta, err := os.ReadFile(filepath.Join(dist, "metadata.json"))
	if err != nil {
		t.Skip("no snapshot build in dist/; run goreleaser release --snapshot --clean --skip=sign,sbom")
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(meta, &m); err != nil || m.Version == "" {
		t.Skipf("dist/metadata.json has no version: %v", err)
	}
	out, err := exec.Command("git", "log", "-1", "--format=%ct").Output()
	if err != nil {
		t.Skipf("no commit time from git: %v", err)
	}
	commit, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		t.Fatalf("git printed %q for the commit time", out)
	}

	archives, err := filepath.Glob(filepath.Join(dist, "audd_"+m.Version+"_*"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, path := range archives {
		name := filepath.Base(path)
		var files []archived
		switch {
		case strings.HasSuffix(name, ".tar.gz"):
			files = tarFiles(t, path)
		case strings.HasSuffix(name, ".zip"):
			files = zipFiles(t, path)
		default:
			continue // a checksum or an SBOM next to the archive
		}
		seen++
		binary := "audd"
		if strings.Contains(name, "_windows_") {
			binary = "audd.exe"
		}
		var names []string
		for _, f := range files {
			names = append(names, f.name)
			if f.modified != commit {
				t.Errorf("%s: %s has the time %d, want the commit's %d", name, f.name, f.modified, commit)
			}
			if f.owner != "" && f.owner != "root:root 0:0" {
				t.Errorf("%s: %s belongs to %s, want root:root 0:0", name, f.name, f.owner)
			}
			want := os.FileMode(0o644)
			if f.name == binary {
				want = 0o755
			}
			if f.mode != want {
				t.Errorf("%s: %s has the mode %v, want %v", name, f.name, f.mode, want)
			}
		}
		sort.Strings(names)
		if got, want := strings.Join(names, " "), "LICENSE README.md "+binary; got != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
	if seen == 0 {
		t.Fatalf("no audd_%s_* archive in dist/", m.Version)
	}
}

// archived is one file inside an archive. owner is empty where the format
// records none (zip).
type archived struct {
	name     string
	modified int64
	mode     os.FileMode
	owner    string
}

func tarFiles(t *testing.T, path string) []archived {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	defer gz.Close()
	if !gz.ModTime.IsZero() || gz.Name != "" {
		t.Errorf("%s: the gzip header carries a time (%v) or a name (%q)", filepath.Base(path), gz.ModTime, gz.Name)
	}
	var files []archived
	r := tar.NewReader(gz)
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if !h.AccessTime.IsZero() || !h.ChangeTime.IsZero() || len(h.PAXRecords) > 0 {
			t.Errorf("%s: %s carries times of the build machine (access %v, change %v, records %v)",
				filepath.Base(path), h.Name, h.AccessTime, h.ChangeTime, h.PAXRecords)
		}
		files = append(files, archived{
			name:     h.Name,
			modified: h.ModTime.Unix(),
			mode:     h.FileInfo().Mode().Perm(),
			owner:    h.Uname + ":" + h.Gname + " " + strconv.Itoa(h.Uid) + ":" + strconv.Itoa(h.Gid),
		})
	}
}

func zipFiles(t *testing.T, path string) []archived {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	defer z.Close()
	var files []archived
	for _, f := range z.File {
		files = append(files, archived{name: f.Name, modified: f.Modified.Unix(), mode: f.Mode().Perm()})
	}
	return files
}
