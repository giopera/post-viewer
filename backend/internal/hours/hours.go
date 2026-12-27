// Package hours reads plain weekly opening_hours and collection_times values,
// so that two of them can be compared day by day, and the days of Poste
// Italiane's timetables.
package hours

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Week has the hours of each day, Monday first: "08:20-13:35" or "12:00"
// (several are sorted and joined by commas), "" when closed.
type Week [7]string

// Add puts one more opening on a day, given in minutes from midnight.
func (w *Week) Add(day, start, end int) {
	s := fmt.Sprintf("%02d:%02d-%02d:%02d", start/60, start%60, end/60, end%60)
	if w[day] != "" {
		v := append(strings.Split(w[day], ","), s)
		sort.Strings(v)
		s = strings.Join(v, ",")
	}
	w[day] = s
}

// Days are the names of the days in the OSM syntax.
var Days = []string{"Mo", "Tu", "We", "Th", "Fr", "Sa", "Su"}

const day = `(?:Mo|Tu|We|Th|Fr|Sa|Su|PH|SH)`

var (
	// "08:20-13:45, Sa 08:20-12:45": a comma that starts a new rule.
	newRule = regexp.MustCompile(`(\d:\d{2}|off|closed)\s*,\s*(` + day + `)`)
	rule    = regexp.MustCompile(`^(` + day + `(?:\s*[-,]\s*` + day + `)*)?\s*:?\s*(.*)$`)
	span    = regexp.MustCompile(`^(\d{1,2}):(\d{2})\s*-\s*(\d{1,2}):(\d{2})$`)
	clock   = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
)

// Opening parses an opening_hours value. ok is false for anything richer than
// weekly hours (seasons, comments, appointments). Rules about holidays only
// ("PH off") are skipped.
func Opening(s string) (Week, bool) {
	if strings.TrimSpace(s) == "24/7" {
		s = "00:00-24:00"
	}
	return parse(s, func(v string) string {
		m := span.FindStringSubmatch(v)
		if m == nil {
			return ""
		}
		return pad(m[1]) + ":" + m[2] + "-" + pad(m[3]) + ":" + m[4]
	})
}

// Collection parses a collection_times value ("Mo-Fr 12:00; Sa 09:00").
// Times without days are not accepted: they do not say when.
func Collection(s string) (Week, bool) {
	if s = strings.TrimSpace(s); s == "" || s[0] >= '0' && s[0] <= '9' {
		return Week{}, false
	}
	return parse(s, func(v string) string {
		m := clock.FindStringSubmatch(v)
		if m == nil {
			return ""
		}
		return pad(m[1]) + ":" + m[2]
	})
}

func pad(h string) string {
	if len(h) == 1 {
		return "0" + h
	}
	return h
}

func parse(s string, value func(string) string) (Week, bool) {
	var w Week
	s = newRule.ReplaceAllString(strings.TrimSpace(s), "$1; $2")
	any := false
	for _, r := range strings.Split(s, ";") {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		m := rule.FindStringSubmatch(r)
		if m == nil || m[2] == "" {
			return w, false
		}
		var vals []string
		if m[2] != "off" && m[2] != "closed" {
			for _, p := range strings.Split(m[2], ",") {
				v := value(strings.TrimSpace(p))
				if v == "" {
					return w, false
				}
				vals = append(vals, v)
			}
			sort.Strings(vals)
		}
		v := strings.Join(vals, ",")
		if m[1] == "" {
			for i := range w {
				w[i] = v
			}
			any = true
			continue
		}
		for _, d := range strings.Split(strings.ReplaceAll(m[1], " ", ""), ",") {
			a, b, ranged := strings.Cut(d, "-")
			i := index(a)
			if i < 0 { // PH, SH
				continue
			}
			any = true
			w[i] = v
			if ranged {
				j := index(b)
				if j < 0 {
					return w, false
				}
				for i != j {
					i = (i + 1) % 7
					w[i] = v
				}
			}
		}
	}
	return w, any
}

func index(d string) int {
	for i, x := range Days {
		if x == d {
			return i
		}
	}
	return -1
}

// String writes the week in the OSM syntax ("Mo-Fr 08:20-13:35; Sa
// 08:20-12:35"), "off" when it is always closed.
func (w Week) String() string {
	if s := w.days(); s != "Mo-Su 00:00-24:00" {
		return s
	}
	return "24/7"
}

func (w Week) days() string {
	var rules []string
	done := [7]bool{}
	for i := range w {
		if w[i] == "" || done[i] {
			continue
		}
		var days []string
		for j := i; j < 7; j++ {
			if w[j] != w[i] {
				continue
			}
			k := j
			for k < 6 && w[k+1] == w[i] {
				k++
			}
			switch {
			case k > j+1:
				days = append(days, Days[j]+"-"+Days[k])
			case k == j+1:
				days = append(days, Days[j], Days[k])
			default:
				days = append(days, Days[j])
			}
			for ; j <= k; j++ {
				done[j] = true
			}
			j--
		}
		rules = append(rules, strings.Join(days, ",")+" "+w[i])
	}
	if len(rules) == 0 {
		return "off"
	}
	return strings.Join(rules, "; ")
}

// Closed tells whether no day has hours.
func (w Week) Closed() bool { return w == Week{} }

// Same compares two weeks, leaving out the days in skip ("Th,Fr").
func Same(a, b Week, skip string) bool {
	for i, d := range Days {
		if a[i] != b[i] && !strings.Contains(skip, d) {
			return false
		}
	}
	return true
}

// Weekday gives the index of a day (Monday 0) of time.
func Weekday(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

// easter is the Sunday of Easter (Gregorian computus).
func easter(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	g := (8*b + 13) / 25
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	n := h + l - 7*m + 114
	return time.Date(y, time.Month(n/31), n%31+1, 0, 0, 0, 0, time.UTC)
}

// Special tells the national holidays, and the eves (14 August, 24 and 31
// December) when post offices close early.
func Special(t time.Time) bool {
	switch t.Format("01-02") {
	case "01-01", "01-06", "04-25", "05-01", "06-02", "08-14", "08-15", "10-04", "11-01", "12-08", "12-24", "12-25", "12-26", "12-31":
		return true
	}
	d := t.Format("2006-01-02")
	e := easter(t.Year())
	return d == e.Format("2006-01-02") || d == e.AddDate(0, 0, 1).Format("2006-01-02")
}

// UncertainDays lists the weekdays ("Th,Fr") whose hours, in the seven days
// from t, are those of a holiday and not the usual ones.
func UncertainDays(t time.Time) string {
	var bad [7]bool
	for i := 0; i < 7; i++ {
		if d := t.AddDate(0, 0, i); Special(d) {
			bad[Weekday(d)] = true
		}
	}
	var out []string
	for i, b := range bad {
		if b {
			out = append(out, Days[i])
		}
	}
	return strings.Join(out, ",")
}

// Merge replaces the uncertain days of a new week with those of the previous
// data, where it had them. It returns the days that stay uncertain.
func Merge(now Week, uncertain string, prev Week, prevUncertain string) (Week, string) {
	var left []string
	for i, d := range Days {
		if !strings.Contains(uncertain, d) {
			continue
		}
		if strings.Contains(prevUncertain, d) {
			left = append(left, d)
			continue
		}
		now[i] = prev[i]
	}
	return now, strings.Join(left, ",")
}
