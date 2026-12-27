package poste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/netx"
)

func TestParsePoint(t *testing.T) {
	day := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	p, err := ParsePoint([]byte(`{"tipoPunto":"UfficioPostale","nomePunto":"ABANO TERME 2","frazionario":"42002","lat":45.35973412,"lon":"11.78935492",
		"indirizzoPunto":"Via Giacomo  Matteotti 4","citta":"Abano Terme","cap":"35031","numeroTelefono":"0497844650",
		"servizi":[{"codice":"ATMH24"},{"codice":"WIFI"}],
		"orari":[{"giorno":"Lunedì","orario":"08:20-19:05"},{"giorno":"Martedì","orario":"08:20-19:05"},{"giorno":"Mercoledì","orario":"08:20-19:05"},
		{"giorno":"Giovedì","orario":"08:20-13:35"},{"giorno":"Venerdì","orario":"08:20-19:05"},{"giorno":"Sabato","orario":"08:20-12:35"},{"giorno":"Domenica","orario":"Chiuso"}]}`),
		source("ufficio"), day)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"ref": "42002", "phone": "+39 0497844650", "@nome": "ABANO TERME 2", "@indirizzo": "Via Giacomo Matteotti 4",
		"atm": "yes", "internet_access": "wlan", "opening_hours": "Mo-We,Fr 08:20-19:05; Th 08:20-13:35; Sa 08:20-12:35", "@incerti": "Th"}
	for k, v := range want {
		if p.Tags[k] != v {
			t.Errorf("%s = %v, want %q", k, p.Tags[k], v)
		}
	}
	if p.ID != "uff:42002" || !p.HasGeom || p.Lon != 11.78935492 {
		t.Errorf("%+v", p)
	}
	p, err = ParsePoint([]byte(`{"tipoPunto":"CassettaPostale","nomePunto":"L8580012","lat":"41.88281","lon":"16.17699","orarioVuotatura":"LUN, MER, VEN alle 12:00"}`), source("cassetta"), day)
	if err != nil || p.ID != "cas:L8580012" || p.Tags["collection_times"] != "Mo,We,Fr 12:00" {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestPhone(t *testing.T) {
	for in, want := range map[string]string{"049 7844650": "+39 0497844650", "+39 049 784 4650": "+39 0497844650", "00390497844650": "+39 0497844650", "": "", "0": "", "n.d.": ""} {
		if got := Phone(in); got != want {
			t.Errorf("Phone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCollectionTimes(t *testing.T) {
	for in, want := range map[string]string{"LUN - VEN alle 12:00": "Mo-Fr 12:00", "MAR, GIO alle 10:00": "Tu,Th 10:00", "tutti i giorni": "", "VEN - LUN alle 10:00": ""} {
		if got := CollectionTimes(in); got != want {
			t.Errorf("CollectionTimes(%q) = %q, want %q", in, got, want)
		}
	}
}

// A fake API with the limits of the real one: every place must be found, from
// nothing known and from an old list.
func TestCrawlFindsEverything(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	type pt struct{ lat, lon float64 }
	var pts []pt
	for i := 0; i < 40; i++ { // towns of up to 200 boxes, one with 45 in one spot
		c := pt{36 + rnd.Float64()*10, 7 + rnd.Float64()*11}
		for j := rnd.Intn(200); j >= 0; j-- {
			pts = append(pts, pt{c.lat + rnd.NormFloat64()*0.03, c.lon + rnd.NormFloat64()*0.03})
		}
	}
	for i := 0; i < 45; i++ {
		pts = append(pts, pt{41.9, 12.5})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Lat, Lon, SpanLat, SpanLon float64
			Limit, Offset              int
		}
		json.NewDecoder(r.Body).Decode(&q)
		list := []map[string]any{}
		n := 0
		for i, p := range pts {
			if math.Abs(p.lat-q.Lat) <= q.SpanLat && math.Abs(p.lon-q.Lon) <= q.SpanLon {
				if n++; n > q.Offset && len(list) < min(q.Limit, 20) {
					list = append(list, map[string]any{"tipoPunto": "CassettaPostale", "nomePunto": fmt.Sprintf("A%07d", i), "lat": p.lat, "lon": p.lon})
				}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"listaPunti": list}})
	}))
	defer srv.Close()
	cfg := &config.Config{PosteAPI: srv.URL}
	src := source("cassetta")
	run := func(known [][2]float64) int {
		queue := Plan(Italy, known, cellTarget)
		found := map[string]bool{}
		requests := 0
		for len(queue) > 0 {
			c := queue[0]
			raw, err := ask(context.Background(), cfg, srv.Client(), src, c)
			if err != nil {
				t.Fatal(err)
			}
			requests++
			for _, r := range raw {
				p, err := ParsePoint(r, src, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				found[p.ID] = true
			}
			queue = append(queue[1:], next(src, c, len(raw))...)
		}
		if len(found) != len(pts) {
			t.Errorf("found %d of %d", len(found), len(pts))
		}
		return requests
	}
	cold := run(nil)
	var known [][2]float64
	for i, p := range pts {
		if i%20 != 0 { // some are new since the last reading
			known = append(known, [2]float64{p.lon, p.lat})
		}
	}
	warm := run(known)
	t.Logf("%d places: %d requests from nothing, %d from the known ones", len(pts), cold, warm)
	if warm >= cold {
		t.Errorf("%d requests from the known places, %d from nothing", warm, cold)
	}
}

func TestRefused(t *testing.T) {
	for status, want := range map[int]bool{400: true, 403: true, 404: true, 408: false, 429: false, 500: false, 503: false} {
		if got := refused(fmt.Errorf("x: %w", &netx.StatusError{Status: status})); got != want {
			t.Errorf("refused(HTTP %d) = %v, want %v", status, got, want)
		}
	}
	if refused(nil) || refused(errors.New("timeout")) {
		t.Error("only an HTTP answer can be a refusal")
	}
}
