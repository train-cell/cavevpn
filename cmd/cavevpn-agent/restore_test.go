package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/explain"
	"github.com/train-cell/cavevpn/internal/storage"
)

// settings are a database that somebody damaged, and the copy of it.
func settings(t *testing.T) (dir string, damaged []byte) {
	t.Helper()
	dir = t.TempDir()
	db, err := storage.OpenAgent(filepath.Join(dir, engine.DatabaseFile), storage.AgentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(context.Background(), func(tx *storage.Tx) error {
		tx.CreateInstallation("in-before", []byte{1}, time.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Backup(filepath.Join(dir, engine.BackupFile)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	damaged = bytes.Repeat([]byte("damaged "), 2048)
	if err := os.WriteFile(filepath.Join(dir, engine.DatabaseFile), damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, damaged
}

func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if f.Name() == rescue.LockFile {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name()] = string(b)
	}
	return out
}

func restorer(dir, answer string, out io.Writer) restore {
	return restore{lang: "en", in: strings.NewReader(answer), out: out, dir: dir, admin: true, command: "sudo cavevpn", start: "START", stop: "STOP",
		lock: func(wait time.Duration) (io.Closer, error) {
			return rescue.Lock(filepath.Join(dir, rescue.LockFile), 0)
		}}
}

func TestCopyOfTheSettingsComesBack(t *testing.T) {
	for name, answer := range map[string]string{"yes": "y\n", "ναι": "Ναι\n", "without a question": ""} {
		dir, damaged := settings(t)
		var out bytes.Buffer
		r := restorer(dir, answer, &out)
		r.yes = answer == ""
		if code := r.run(); code != rescue.Fine || !strings.Contains(out.String(), "START") || r.yes == strings.Contains(out.String(), "[y/N]") {
			t.Fatalf("%s: %d\n%s", name, code, &out)
		}
		db, err := storage.OpenAgent(filepath.Join(dir, engine.DatabaseFile), storage.AgentOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s, err := db.Load(context.Background())
		if err != nil || s.InstallationID != "in-before" {
			t.Errorf("%s: %+v %v", name, s, err)
		}
		db.Close()
		kept, _ := filepath.Glob(filepath.Join(dir, engine.DatabaseFile+".damaged-*"))
		if len(kept) != 1 || !strings.Contains(out.String(), kept[0]) {
			t.Fatalf("%s: %q\n%s", name, kept, &out)
		}
		if b, _ := os.ReadFile(kept[0]); !bytes.Equal(b, damaged) {
			t.Errorf("%s: the file that was there is gone", name)
		}
	}
}

func TestCopyOfTheSettingsStaysWhereItIs(t *testing.T) {
	for name, c := range map[string]struct {
		change func(dir string, r *restore) error
		code   int
		says   string
	}{
		"no rights": {func(_ string, r *restore) error { r.admin = false; return nil }, rescue.Cannot, "sudo cavevpn restore-settings"},
		"no copy":   {func(dir string, _ *restore) error { return os.Remove(filepath.Join(dir, engine.BackupFile)) }, rescue.Attention, "There is no copy"},
		"no answer": {func(string, *restore) error { return nil }, rescue.Attention, "Nothing was changed"},
		"said no":   {func(_ string, r *restore) error { r.in = strings.NewReader("n\n"); return nil }, rescue.Attention, "Nothing was changed"},
		"bad copy": {func(dir string, _ *restore) error {
			return os.WriteFile(filepath.Join(dir, engine.BackupFile), []byte(strings.Repeat("x", 9000)), 0o600)
		}, rescue.Attention, "cannot read the copy"},
		"service on": {nil, rescue.Cannot, "STOP"},
	} {
		dir, _ := settings(t)
		var out bytes.Buffer
		r := restorer(dir, "", &out)
		if c.change == nil {
			service, err := rescue.Lock(filepath.Join(dir, rescue.LockFile), 0)
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			r.yes = true
		} else if err := c.change(dir, &r); err != nil {
			t.Fatal(err)
		}
		before := files(t, dir)
		if code := r.run(); code != c.code || !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: %d\n%s", name, code, &out)
		}
		after := files(t, dir)
		if len(before) != len(after) {
			t.Errorf("%s: other files", name)
		}
		for f, b := range before {
			if after[f] != b {
				t.Errorf("%s: %s was changed", name, f)
			}
		}
	}
}

// Whoever reads that the settings are damaged learns the name of the copy and
// the command that brings it back.
func TestDamagedSettingsNameTheWayBack(t *testing.T) {
	for _, lang := range []string{"el", "en"} {
		do := explain.For("DATABASE_DAMAGED", lang).Do
		if !strings.Contains(do, engine.BackupFile) || !strings.Contains(do, "cavevpn "+restoreName) {
			t.Errorf("%s: %s", lang, do)
		}
	}
}

func TestWordsOfTheRestoreAreInBothLanguages(t *testing.T) {
	for key, w := range restoreWords {
		if w[0] == "" || w[1] == "" || strings.Count(w[0], "%s") != strings.Count(w[1], "%s") {
			t.Errorf("%s: %q", key, w)
		}
	}
}
