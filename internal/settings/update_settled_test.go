package settings

import (
	"encoding/json"
	"os"
	"testing"
)

// A settings file written before magpie stopped asking for a newer version
// by itself (no updateSettled) is read as off: the upgrade turns the check
// off without a trip to Settings. A file that says which way it was chosen,
// either way, keeps what it says.
func TestOlderSettingsCheckOff(t *testing.T) {
	for _, c := range []struct {
		file string
		off  bool
	}{
		{`{"theme":"dark"}`, true},
		{`{}`, true},
		{`{"noAutoUpdate":false}`, true},
		{`{"noAutoUpdate":false,"updateSettled":true}`, false},
		{`{"noAutoUpdate":true,"updateSettled":true}`, true},
	} {
		t.Run(c.file, func(t *testing.T) {
			dockHome(t)
			if err := os.WriteFile(Path(), []byte(c.file), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := LoadChecked()
			if err != nil {
				t.Fatal(err)
			}
			if s.NoAutoUpdate != c.off || !s.UpdateSettled {
				t.Fatalf("%s read as off %v settled %v", c.file, s.NoAutoUpdate, s.UpdateSettled)
			}
			if err := Save(s); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(Path())
			var w Settings
			if err := json.Unmarshal(b, &w); err != nil {
				t.Fatal(err)
			}
			if w.NoAutoUpdate != c.off || !w.UpdateSettled {
				t.Fatalf("%s written back as %s", c.file, b)
			}
			// read again, it stays: the migration runs once
			if s, _ = LoadChecked(); s.NoAutoUpdate != c.off {
				t.Fatalf("%s changed on a second read: off %v", c.file, s.NoAutoUpdate)
			}
			// a check turned on after that is a choice, not an unread file
			w.NoAutoUpdate = false
			if err := Save(w); err != nil {
				t.Fatal(err)
			}
			if s, _ = LoadChecked(); s.NoAutoUpdate {
				t.Fatalf("%s: a check turned on was read as never chosen", c.file)
			}
		})
	}
}

// A new install (no settings file) asks nothing by itself, and what it saves
// says so, so the next read doesn't take it for an older file.
func TestNewInstallChecksNothing(t *testing.T) {
	dockHome(t)
	os.Remove(Path())
	s, err := LoadChecked()
	if err != nil {
		t.Fatal(err)
	}
	if !s.NoAutoUpdate || !s.UpdateSettled || s.UpdateEvery != 360 {
		t.Fatalf("a new install: off %v settled %v every %d", s.NoAutoUpdate, s.UpdateSettled, s.UpdateEvery)
	}
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
	if s, _ = LoadChecked(); !s.NoAutoUpdate || !s.UpdateSettled {
		t.Fatalf("a new install's first save read back as off %v settled %v", s.NoAutoUpdate, s.UpdateSettled)
	}
}
