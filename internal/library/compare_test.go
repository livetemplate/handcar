package library

import (
	"strings"
	"testing"
)

func copiedLibrary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, l := range []Learning{
		{ID: "l0000000000a1", Text: "Old: short.", Status: StatusAccepted},
		{ID: "l0000000000a2", Text: "Old: long sentences.", Status: StatusAccepted},
		{ID: "l0000000000a3", Text: "Old: alone.", Status: StatusAccepted},
		{ID: "l0000000000b1", Text: "New: short, one line.", Status: StatusAccepted},
		{ID: "l0000000000b2", Text: "New: short sentences.", Status: StatusAccepted},
	} {
		l.UpdatedAt = "2026-01-01T00:00:00Z"
		if err := Append(dir+"/"+LearningsFile, l); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveCopied(dir, Copied{From: "/old", IDs: []string{"l0000000000a1", "l0000000000a2", "l0000000000a3"}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func statuses(dir string) map[string]string {
	out := map[string]string{}
	for _, l := range LoadLearnings(dir) {
		out[l.ID[len(l.ID)-2:]] = l.Status
	}
	return out
}

func TestCompare_AsksAboutAClash(t *testing.T) {
	for keep, want := range map[string][2]string{
		KeepOld:  {StatusAccepted, StatusSuperseded},
		KeepNew:  {StatusSuperseded, StatusAccepted},
		KeepBoth: {StatusAccepted, StatusAccepted},
	} {
		dir := copiedLibrary(t)
		if p := ComparePrompt(dir); !strings.Contains(p, "Old: alone.") || !strings.Contains(p, "New: short sentences.") {
			t.Fatalf("the prompt lacks a rule:\n%s", p)
		}
		if err := Compare(dir, [][2]string{{"l0000000000b1", "l0000000000a1"}}, [][2]string{{"l0000000000a2", "l0000000000b2"}}); err != nil {
			t.Fatal(err)
		}
		if s := statuses(dir); s["a1"] != StatusSuperseded || s["a3"] != StatusAccepted || s["a2"] != StatusSuperseded || s["b2"] != StatusAccepted {
			t.Fatalf("before the answer: %v; the newer rule must hold", s)
		}
		open := OpenClashes(dir)
		if len(open) != 1 || open[0][0].ID != "l0000000000a2" {
			t.Fatalf("open clashes: %v", open)
		}
		if ComparePrompt(dir) != "" {
			t.Error("it is compared a second time")
		}
		if err := SettleClash(dir, "l0000000000a2", "l0000000000b2", keep); err != nil {
			t.Fatal(err)
		}
		if s := statuses(dir); s["a2"] != want[0] || s["b2"] != want[1] {
			t.Errorf("%s: old %s, new %s; want %v", keep, s["a2"], s["b2"], want)
		}
		if len(OpenClashes(dir)) != 0 {
			t.Errorf("%s: still open", keep)
		}
	}
}

func TestCompare_RefusesWhatIsNotAPair(t *testing.T) {
	dir := copiedLibrary(t)
	for _, p := range [][2]string{{"l0000000000b2", "l0000000000a2"}, {"l0000000000a2", "lffffffffffff"}} {
		if err := Compare(dir, nil, [][2]string{p}); err == nil {
			t.Errorf("clash %v was taken", p)
		}
	}
	if s := statuses(dir); s["a2"] != StatusAccepted {
		t.Errorf("a refused call changed a rule: %v", s)
	}
}
