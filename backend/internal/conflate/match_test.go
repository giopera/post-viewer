package conflate

import (
	"reflect"
	"testing"
)

func TestOwner(t *testing.T) {
	for _, c := range []struct {
		tags Tags
		want int
	}{
		{Tags{"operator": "Poste Italiane"}, OfPoste},
		{Tags{"operator": "Poste italiane S.p.A."}, OfPoste},
		{Tags{"operator": "Posteitaliane"}, OfPoste},
		{Tags{"brand": "Poste Italiane;DHL"}, OfPoste},
		{Tags{"brand": "Lockeritalia"}, OfPoste},
		{Tags{"name": "Ufficio Postale"}, Unknown},
		{Tags{"name": "Poste"}, OfPoste},
		{Tags{}, Unknown},
		{Tags{"operator": "Poste Vaticane"}, OfOthers},
		{Tags{"operator": "Poste San Marino"}, OfOthers},
		{Tags{"operator": "La Poste"}, OfOthers},
		{Tags{"operator": "Pošta Slovenije"}, OfOthers},
		{Tags{"operator": "Esselunga"}, OfOthers},
		{Tags{"name": "Mail Boxes Etc."}, OfOthers},
		{Tags{"brand": "InPost", "operator": "InPost"}, OfOthers},
		{Tags{"operator": "DHL", "name": "Locker"}, OfOthers},
	} {
		if got := Owner(c.tags); got != c.want {
			t.Errorf("Owner(%v) = %d, want %d", c.tags, got, c.want)
		}
	}
}

func TestCodes(t *testing.T) {
	if got := Codes(Ufficio, Tags{"ref": "42002;42003"}); !reflect.DeepEqual(got, []string{"uff:42002", "uff:42003"}) {
		t.Error(got)
	}
	if got := Codes(Cassetta, Tags{"ref": "l8580012"}); !reflect.DeepEqual(got, []string{"cas:L8580012"}) {
		t.Error(got)
	}
	if got := Codes(Ufficio, Tags{"ref": "Biella 6 - Frazionario 90310"}); !reflect.DeepEqual(got, []string{"uff:90310"}) {
		t.Error(got)
	}
	if got := Codes(Ufficio, Tags{"ref": "Verona 21"}); got != nil {
		t.Error(got)
	}
}

func TestTagCheck(t *testing.T) {
	poste := Tags{"operator": "Poste Italiane", "ref": "42002", "phone": "+39 0497844650",
		"opening_hours": "Mo-We,Fr 08:20-19:05; Th 08:20-13:35; Sa 08:20-12:35", "@incerti": "Th", "atm": "yes"}
	osm := Tags{"operator": "Poste italiane", "ref": "42002", "contact:phone": "049 7844650",
		"opening_hours": "Mo-Fr 08:20-19:05; Sa 08:20-12:35; PH off"}
	st, diff := TagCheck(Ufficio, poste, osm)
	if st != "ok" || diff["opening_hours"][2] != "equiv" || diff["phone"][2] != "equiv" || diff["atm"] != [3]any{} {
		t.Error(st, diff)
	}
	osm["opening_hours"] = "Mo-Fr 08:20-13:35; Sa 08:20-12:35"
	delete(osm, "contact:phone")
	if st, diff = TagCheck(Ufficio, poste, osm); st != "conflict" || diff["phone"][2] != "missing" {
		t.Error(st, diff)
	}
	osm["opening_hours"] = `Mo-Fr 08:20-13:35; Dec 24 off "chiuso"`
	if st, _ = TagCheck(Ufficio, poste, osm); st != "missing" {
		t.Error(st)
	}
	if st, _ = TagCheck(Cassetta, Tags{"ref": "L8580012", "collection_times": "Mo,We,Fr 12:00"},
		Tags{"ref": "L8580012", "collection_times": "Mo, We, Fr 12:00; PH off"}); st != "ok" {
		t.Error(st)
	}
}

func TestClassify(t *testing.T) {
	off, box := Radii{75, 250, 500}, Radii{50, 150, 150}
	one, zero := 1.0, 0.0
	for _, c := range []struct {
		c    Cand
		r    Radii
		want string
	}{
		{Cand{Kind: Ufficio, Ref: true, Dist: 3000}, off, "ref"},
		{Cand{Kind: Ufficio, Dist: 40, Owner: Unknown}, off, "near"},
		{Cand{Kind: Ufficio, Dist: 40, Owner: OfOthers}, off, ""},
		{Cand{Kind: Ufficio, Dist: 200, Owner: OfPoste, Sim: &zero}, off, "probable"},
		{Cand{Kind: Ufficio, Dist: 200, Owner: Unknown}, off, "probable"},
		{Cand{Kind: Ufficio, Dist: 200, Owner: Unknown, Sim: &zero}, off, ""},
		{Cand{Kind: Ufficio, Dist: 400, Owner: OfPoste, Sim: &one}, off, "probable"},
		{Cand{Kind: Ufficio, Dist: 400, Owner: OfPoste}, off, ""},
		{Cand{Kind: Cassetta, Dist: 120, Owner: Unknown}, box, "probable"},
		{Cand{Kind: Cassetta, Dist: 20, Approx: true}, box, ""},
		{Cand{Kind: Locker, Dist: 120, Owner: Unknown}, box, ""},
		{Cand{Kind: Locker, Dist: 120, Owner: OfPoste}, box, "probable"},
	} {
		if got := Classify(c.c, c.r); got != c.want {
			t.Errorf("Classify(%+v) = %q, want %q", c.c, got, c.want)
		}
	}
}

func TestSimilarity(t *testing.T) {
	p := Tags{"@nome": "Frattamaggiore Via Stanzione", "@indirizzo": "Via Massimo Stanzione 12"}
	if s := Similarity(p, Tags{"name": "Poste Italiane"}); s != nil {
		t.Error("a generic name says nothing", *s)
	}
	if s := Similarity(p, Tags{"addr:street": "Via Stanzione", "addr:housenumber": "12"}); s == nil || *s != 1 {
		t.Error("same address", s)
	}
	if s := Similarity(p, Tags{"name": "Ufficio Postale di Frattamaggiore"}); s == nil || *s != 1 {
		t.Error("same name", s)
	}
	if s := Similarity(p, Tags{"name": "Ufficio Postale Grumo Nevano"}); s == nil || *s != 0 {
		t.Error("another office", s)
	}
}
