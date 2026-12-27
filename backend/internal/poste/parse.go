// Package poste reads the lists of places. Post offices, post boxes, lockers
// and pickup points of Poste Italiane come from the API behind the map of
// poste.it (crawl.go) or, as a first start and a fallback, from All The Places
// (atp.go). Those of the couriers come from their own sites (inpost.go,
// fedex.go) or from All The Places (Amazon and Kipoint).
package poste

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/hours"
)

// Place is one office, box, locker or pickup point, with its tags in the OSM vocabulary.
// Keys starting with "@" are not OSM tags (address, name on Poste's map...).
type Place struct {
	ID, Kind string // the network is the one of the source
	HasGeom  bool
	Approx   bool // the position is shared with places at other addresses
	Lon, Lat float64
	Tags     conflate.Tags
}

// Source describes how each kind is asked for and identified.
type Source struct {
	Key       string // name of the list, unique
	Kind, Net string // together they are unique too
	Prefix    string
	Type      string // tipoPunto of the API of Poste, "" for the couriers
	Spider    string // All The Places, "" if it has none
}

// State is the key of the state of the list in kv_state.
func (s Source) State() string { return "list." + s.Key }

// Sources are the lists. Those of Poste are read in this order.
var Sources = []Source{
	{"ufficio", conflate.Ufficio, conflate.Poste, "uff:", "UfficioPostale", "poste_italiane_it"},
	{"locker", conflate.Locker, conflate.Poste, "loc:", "PuntoPosteLocker", ""},
	{"puntoposte", conflate.Ritiro, conflate.Poste, "lis:", "PuntoPosteLis", ""},
	{"cassetta", conflate.Cassetta, conflate.Poste, "cas:", "CassettaPostale", "poste_italiane_postboxes_it"},
	{"amazon", conflate.Locker, conflate.Amazon, "amz:", "", "amazon_locker_it"},
	{"kipoint", conflate.Ritiro, conflate.Kipoint, "kip:", "", "kipoint_it"},
	inpostLockers, inpostShops, fedexShops,
}

// posteSources are the lists on the map of Poste.
func posteSources() []Source {
	var out []Source
	for _, s := range Sources {
		if s.Type != "" {
			out = append(out, s)
		}
	}
	return out
}

var (
	inpostLockers = Source{"inpost_locker", conflate.Locker, conflate.InPost, "inp:", "", ""}
	inpostShops   = Source{"inpost_ritiro", conflate.Ritiro, conflate.InPost, "inp:", "", ""}
	fedexShops    = Source{"fedex", conflate.Ritiro, conflate.FedEx, "fdx:", "", ""}
)

// flex is a JSON string or number, kept as text ("" for null).
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = ""
		return nil
	}
	var s string
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	} else {
		s = string(b)
	}
	*f = flex(strings.TrimSpace(s))
	return nil
}

// punto is a location as the API gives it.
type punto struct {
	Tipo        string `json:"tipoPunto"`
	Nome        flex   `json:"nomePunto"`
	Frazionario flex   `json:"frazionario"`
	Lat         flex   `json:"lat"`
	Lon         flex   `json:"lon"`
	Indirizzo   flex   `json:"indirizzoPunto"`
	Citta       flex   `json:"citta"`
	CAP         flex   `json:"cap"`
	Provincia   flex   `json:"provincia"`
	Telefono    flex   `json:"numeroTelefono"`
	Vuotatura   flex   `json:"orarioVuotatura"`
	Orari       []struct {
		Giorno flex `json:"giorno"`
		Orario flex `json:"orario"`
	} `json:"orari"`
	Servizi []struct {
		Codice flex `json:"codice"`
	} `json:"servizi"`
}

var spaces = regexp.MustCompile(`\s+`)

func clean(f flex) string { return strings.TrimSpace(spaces.ReplaceAllString(string(f), " ")) }

func set(t conflate.Tags, k, v string) {
	if v != "" {
		t[k] = v
	}
}

// partnerTags are the tags of a shop where parcels are handed over.
func partnerTags(brand, wikidata string, in, out bool) conflate.Tags {
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return ""
	}
	t := conflate.Tags{"post_office": "post_partner", "post_office:brand": brand}
	set(t, "post_office:brand:wikidata", wikidata)
	set(t, "post_office:parcel_from", yes(in))
	set(t, "post_office:parcel_to", yes(out))
	set(t, "post_office:parcel_pickup", yes(out))
	return t
}

// baseTags are the tags every place of a list has.
func baseTags(src Source) conflate.Tags {
	switch src.Net {
	case conflate.Amazon:
		return conflate.Tags{"amenity": "parcel_locker", "brand": "Amazon Locker", "brand:wikidata": "Q16974764", "parcel_pickup": "yes"}
	case conflate.InPost:
		if src.Kind == conflate.Locker {
			return conflate.Tags{"amenity": "parcel_locker", "brand": "InPost", "brand:wikidata": "Q3182097", "parcel_pickup": "yes", "parcel_mail_in": "yes"}
		}
		return partnerTags("InPost", "Q3182097", true, true)
	case conflate.Kipoint:
		return conflate.Tags{"office": "courier", "brand": "Kipoint", "brand:wikidata": "Q115309531"}
	}
	if src.Kind == conflate.Ritiro {
		return partnerTags("Punto Poste", "", true, true)
	}
	t := conflate.Tags{"operator": "Poste Italiane", "operator:wikidata": "Q495026"}
	switch src.Kind {
	case conflate.Ufficio:
		t["amenity"] = "post_office"
	case conflate.Cassetta:
		t["amenity"] = "post_box"
	case conflate.Locker:
		t["amenity"] = "parcel_locker"
		t["brand"] = "PuntoPoste"
		t["brand:wikidata"] = "Q110748322"
	}
	return t
}

// position reads the coordinates; ok is false outside Italy and its enclaves.
func position(lat, lon string) (x, y float64, ok bool) {
	y, e1 := strconv.ParseFloat(strings.Replace(lat, ",", ".", 1), 64)
	x, e2 := strconv.ParseFloat(strings.Replace(lon, ",", ".", 1), 64)
	return x, y, e1 == nil && e2 == nil && x > 6 && x < 19 && y > 35 && y < 47.5
}

// ParsePoint reads one location of the API, as it was on day.
func ParsePoint(raw []byte, src Source, day time.Time) (Place, error) {
	var p punto
	if err := json.Unmarshal(raw, &p); err != nil {
		return Place{}, err
	}
	ref := clean(p.Nome)
	if src.Kind != conflate.Cassetta && clean(p.Frazionario) != "" {
		ref = clean(p.Frazionario)
	}
	if ref == "" {
		return Place{}, fmt.Errorf("%s without a code", src.Type)
	}
	pl := Place{ID: src.Prefix + ref, Kind: src.Kind, Tags: baseTags(src)}
	pl.Lon, pl.Lat, pl.HasGeom = position(string(p.Lat), string(p.Lon))
	t := pl.Tags
	t["ref"] = ref
	if src.Kind != conflate.Cassetta && clean(p.Nome) != ref {
		set(t, "@nome", clean(p.Nome))
	}
	set(t, "@indirizzo", clean(p.Indirizzo))
	set(t, "@citta", clean(p.Citta))
	set(t, "@cap", clean(p.CAP))
	set(t, "@provincia", clean(p.Provincia))
	set(t, "phone", Phone(clean(p.Telefono)))
	if src.Kind == conflate.Cassetta {
		set(t, "collection_times", CollectionTimes(clean(p.Vuotatura)))
	} else if len(p.Orari) > 0 {
		var w hours.Week
		good := true
		for _, o := range p.Orari {
			good = good && readDay(&w, clean(o.Giorno), clean(o.Orario))
		}
		if good {
			setHours(t, w, hours.UncertainDays(day))
		}
	}
	for _, s := range p.Servizi {
		switch s.Codice {
		case "ATMH24", "ATMNONH24":
			t["atm"] = "yes"
		case "WIFI":
			t["internet_access"] = "wlan"
		}
	}
	return pl, nil
}

// setHours writes the opening hours. The map gives the hours of the next seven
// days, so a holiday among them changes its weekday: @incerti lists those days.
func setHours(t conflate.Tags, w hours.Week, uncertain string) {
	delete(t, "opening_hours")
	delete(t, "@incerti")
	delete(t, "@chiuso")
	if hours.Same(w, hours.Week{}, uncertain) {
		t["@chiuso"] = "yes" // closed for the whole week: works, or closed for good
		return
	}
	t["opening_hours"] = w.String()
	set(t, "@incerti", uncertain)
}

var (
	itDays = map[string]int{"lun": 0, "mar": 1, "mer": 2, "gio": 3, "ven": 4, "sab": 5, "dom": 6}
	timeRe = regexp.MustCompile(`(\d{1,2})[:.](\d{2})`)
)

func itDay(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) < 3 {
		return 0, false
	}
	d, ok := itDays[s[:3]]
	return d, ok
}

// readDay reads the hours of a day: "08:20-13:35", "08:20 - 13:35 / 14:30 -
// 19:05", "Chiuso".
func readDay(w *hours.Week, day, value string) bool {
	i, ok := itDay(day)
	if !ok {
		return false
	}
	m := timeRe.FindAllStringSubmatch(value, -1)
	if len(m) == 0 {
		w[i] = ""
		return value == "" || strings.HasPrefix(strings.ToLower(value), "chius")
	}
	if len(m)%2 != 0 {
		return false
	}
	var spans []string
	for k := 0; k < len(m); k += 2 {
		spans = append(spans, fmt.Sprintf("%02s:%s-%02s:%s", m[k][1], m[k][2], m[k+1][1], m[k+1][2]))
	}
	w[i] = strings.Join(spans, ",")
	return true
}

var collection = regexp.MustCompile(`(?i)^([a-z ,\-]+?)\s+alle\s+(\d{1,2})[:.](\d{2})$`)

// CollectionTimes turns "LUN - VEN alle 12:00" or "MAR, GIO alle 10:00" into
// the OSM syntax, "" when it has anything else.
func CollectionTimes(s string) string {
	m := collection.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	var w hours.Week
	for _, part := range strings.Split(m[1], ",") {
		a, b, ranged := strings.Cut(part, "-")
		i, ok := itDay(a)
		if !ok {
			return ""
		}
		j := i
		if ranged {
			if j, ok = itDay(b); !ok || j < i {
				return ""
			}
		}
		for ; i <= j; i++ {
			w[i] = fmt.Sprintf("%02s:%s", m[2], m[3])
		}
	}
	return w.String()
}

var notDigit = regexp.MustCompile(`\D`)

// Phone writes an Italian number as +39 and the digits, "" if it is not one.
func Phone(s string) string {
	d := notDigit.ReplaceAllString(s, "")
	if strings.HasPrefix(strings.TrimSpace(s), "+") || strings.HasPrefix(d, "0039") {
		d = strings.TrimPrefix(strings.TrimPrefix(d, "00"), "39")
	}
	if len(d) < 6 || len(d) > 11 || strings.Trim(d, "0") == "" {
		return ""
	}
	return "+39 " + d
}

// MarkApprox flags the positions shared by places of the same kind with
// different addresses (the centre of a town).
func MarkApprox(places []Place) int {
	key := func(p Place) [2]int64 {
		return [2]int64{int64(math.Round(p.Lon * 1e5)), int64(math.Round(p.Lat * 1e5))}
	}
	addrs := map[[2]int64]map[string]bool{}
	for _, p := range places {
		if p.HasGeom {
			k := key(p)
			if addrs[k] == nil {
				addrs[k] = map[string]bool{}
			}
			a, _ := p.Tags["@indirizzo"].(string)
			addrs[k][conflate.AddressKey(a)] = true
		}
	}
	n := 0
	for i := range places {
		if places[i].HasGeom && len(addrs[key(places[i])]) > 1 {
			places[i].Approx = true
			n++
		}
	}
	return n
}
