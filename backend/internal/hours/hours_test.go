package hours

import (
	"testing"
	"time"
)

func TestOpening(t *testing.T) {
	for in, want := range map[string]string{
		"Mo-Fr 08:20-13:35; Sa 08:20-12:35; Su closed":                    "Mo-Fr 08:20-13:35; Sa 08:20-12:35",
		"Mo-Fr 08:20-13:45, Sa 08:20-12:45; Su, PH off":                   "Mo-Fr 08:20-13:45; Sa 08:20-12:45",
		"Mo-Fr 8:20-13:35;Sa 08:20-12:35;PH off":                          "Mo-Fr 08:20-13:35; Sa 08:20-12:35",
		"Mo,We,Fr,Su closed; Tu,Th 08:20-13:45; Sa 08:20-12:45":           "Tu,Th 08:20-13:45; Sa 08:20-12:45",
		"Mo-We,Fr 08:20-19:05; Th 08:20-13:35; Sa 08:20-12:35; Su closed": "Mo-We,Fr 08:20-19:05; Th 08:20-13:35; Sa 08:20-12:35",
		"24/7":                          "24/7",
		"Mo-Su 00:00-24:00":             "24/7",
		"Mo-Su closed":                  "off",
		"Mo-Fr 09:00-12:00,15:00-18:00": "Mo-Fr 09:00-12:00,15:00-18:00",
	} {
		w, ok := Opening(in)
		if !ok || w.String() != want {
			t.Errorf("Opening(%q) = %q, %v; want %q", in, w.String(), ok, want)
		}
	}
	for _, in := range []string{"", "PH off", `Mo-Fr "su appuntamento"`, "Jun-Aug: Mo 08:00-12:00", "sunrise-sunset", "Mo-Fr 12:00"} {
		if w, ok := Opening(in); ok {
			t.Errorf("Opening(%q) = %q, want not ok", in, w.String())
		}
	}
}

func TestCollection(t *testing.T) {
	for in, want := range map[string]string{
		"Mo-Fr 12:00": "Mo-Fr 12:00", "Tu, Th 10:00": "Tu,Th 10:00", "Mo, We, Fr 10:00; PH off": "Mo,We,Fr 10:00",
		"Mo-Fr 12:00; Sa-Su off": "Mo-Fr 12:00", "Mo-Fr 08:30;Sa 08:00": "Mo-Fr 08:30; Sa 08:00",
	} {
		w, ok := Collection(in)
		if !ok || w.String() != want {
			t.Errorf("Collection(%q) = %q, %v; want %q", in, w.String(), ok, want)
		}
	}
	for _, in := range []string{"10:00", "Mo-Fr", "Mo-Fr 08:00-12:00"} {
		if _, ok := Collection(in); ok {
			t.Errorf("Collection(%q): want not ok", in)
		}
	}
}

func TestUncertain(t *testing.T) {
	d := func(s string) time.Time { x, _ := time.Parse("2006-01-02", s); return x }
	for in, want := range map[string]string{
		"2026-12-18": "Th", "2026-12-27": "Th,Fr", "2026-02-10": "", "2026-04-01": "Mo,Su", "2027-03-26": "Mo,Su",
	} {
		if got := UncertainDays(d(in)); got != want {
			t.Errorf("UncertainDays(%s) = %q, want %q", in, got, want)
		}
	}
	now, _ := Opening("Mo-We 08:20-19:05; Th 08:20-13:35; Sa 08:20-12:35")
	prev, _ := Opening("Mo-Th 08:20-19:05; Fr 08:20-13:00; Sa 08:20-12:35")
	w, left := Merge(now, "Th,Fr", prev, "Fr")
	if w.String() != "Mo-Th 08:20-19:05; Sa 08:20-12:35" || left != "Fr" {
		t.Errorf("Merge = %q, left %q", w, left)
	}
	if !Same(now, prev, "Th,Fr") || Same(now, prev, "Th") {
		t.Error("Same ignores the wrong days")
	}
}
