// Package conflate matches the post offices and post boxes of Poste Italiane,
// and the parcel lockers and pickup points of Poste and of the couriers, to the
// ones on OSM.
//
// Every result has independent classifications plus flags.
//
// Match type (how a place of a list was found on OSM):
//
//	ref         the OSM object carries its code (ref), within RefRadius (5 km).
//	near        an OSM object of the same kind within Near.
//	probable    farther, up to Match: any box or locker; an office up to Same
//	            if OSM says it is of Poste or has no name to compare (offices are
//	            seldom closer than 300 m), farther with a similar name or the
//	            same address.
//	host        a pickup point whose shop is on OSM, without this service.
//	poste_only  no suitable OSM object.
//	osm_only    an OSM object (offices and boxes: of Poste or of nobody in
//	            particular) with no place of a list assigned.
//
// Tag status (matched places only):
//
//	ok         every compared tag is on OSM with the same (or an equivalent) value.
//	missing    no conflicts, but some tags are absent on OSM.
//	conflict   at least one tag is present on both sides with different values.
//
// Kind: ufficio, cassetta, locker or ritiro (shops and branches where parcels are
// handed over); only objects of the same kind are matched, and lockers and pickup
// points only within their network (nets.go).
// ambiguous: another OSM object is an almost equally good candidate. approx:
// Poste puts places with different addresses in the same position.
package conflate

import (
	"math"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/giopera/post-viewer/backend/internal/hours"
	"github.com/giopera/post-viewer/backend/internal/pyval"
)

// Tags is a tag dictionary (values are usually strings).
type Tags = pyval.Tags

// Kinds of place.
const (
	Ufficio  = "ufficio"
	Cassetta = "cassetta"
	Locker   = "locker"
	Ritiro   = "ritiro"
)

// ModelVersion: bump when the meaning of the result table changes; the worker
// then rebuilds the comparison on start-up instead of waiting for new data.
const ModelVersion = 2

func splitValues(v any) []string {
	var out []string
	if !pyval.Truthy(v) {
		return nil
	}
	for _, p := range strings.FieldsFunc(str(v), func(r rune) bool { return r == ';' || r == ',' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// OSMKind says what an OSM object of the feed is, "" if nothing of ours.
func OSMKind(osm Tags) string {
	switch str(osm["amenity"]) {
	case "post_office":
		return Ufficio
	case "post_box":
		return Cassetta
	case "parcel_locker":
		return Locker
	}
	if strings.Contains(str(osm["vending"]), "parcel_") {
		return Locker
	}
	if IsPartner(osm) || str(osm["office"]) == "courier" || str(osm["amenity"]) == "post_depot" {
		return Ritiro
	}
	return ""
}

// codeRe are the codes of Poste: the "frazionario" of the offices and the
// number on the plate of the boxes. The lockers have no known pattern.
var codeRe = map[string]*regexp.Regexp{
	Ufficio:  regexp.MustCompile(`\b\d{5}\b`),
	Cassetta: regexp.MustCompile(`\b[A-Z]\d{7}\b`),
}

// Codes are the codes an OSM object carries in ref ("42002", "Frazionario
// 42002"), as identifiers of the places (uff:42002).
func Codes(kind string, osm Tags) []string {
	prefix := map[string]string{Ufficio: "uff:", Cassetta: "cas:"}[kind]
	if prefix == "" {
		return netCodes(kind, osm)
	}
	ref := strings.ToUpper(str(osm["ref"]))
	found := splitValues(ref)
	if re := codeRe[kind]; re != nil {
		found = re.FindAllString(ref, -1)
	}
	var out []string
	for _, c := range found {
		out = append(out, prefix+c)
	}
	return out
}

// Owner of an OSM object.
const (
	Ours = iota
	Unknown
	OfOthers
)

var (
	posteRe = regexp.MustCompile(`\b(poste ?italiane|puntoposte|punto poste|poste|posta italiana|locker ?italia|banco ?posta|postamat)\b`)
	// Companies with their own offices, boxes and lockers, and the posts of
	// the neighbouring countries.
	othersRe = regexp.MustCompile(`\b(inpost|amazon|dhl|gls|brt|bartolini|ups|fedex|tnt|sda|nexive|mbe|mail boxes( etc)?|esselunga|fermopoint|indabox|paketomat|la nuova posta|quiposte|vatican\w*|scv|svizzer\w*|san marino|slovenije|die post|la poste|osterreichische\w*|swiss post|postnl|citypost|sailpost|friendpost|globe postal service|gps)\b`)
)

// Owner tells whether an OSM object belongs to Poste Italiane, going by
// operator and brand, then by name.
func Owner(osm Tags) int {
	if str(osm["operator:wikidata"]) == "Q495026" || str(osm["brand:wikidata"]) == "Q495026" || str(osm["brand:wikidata"]) == "Q110748322" {
		return Ours
	}
	for _, keys := range [][]string{{"operator", "brand", "network"}, {"name", "official_name", "alt_name"}} {
		others, some := false, false
		for _, k := range keys {
			n := NormName(str(osm[k]))
			if n == "" {
				continue
			}
			some = true
			o := othersRe.MatchString(n)
			// "Poste Italiane;DHL" is of Poste, "Poste Vaticane" and "La Poste" are not.
			if posteRe.MatchString(n) && (!o || strings.Contains(n, "italia")) {
				return Ours
			}
			others = others || o
		}
		switch {
		case others:
			return OfOthers
		case some && keys[0] == "operator":
			return OfOthers // another company
		}
	}
	if str(osm["post_office"]) == "post_partner" {
		return OfOthers
	}
	return Unknown
}

var (
	nonAlnum = regexp.MustCompile(`[^a-z0-9 ]`)
	spaces   = regexp.MustCompile(`\s+`)
	legal    = regexp.MustCompile(`\b(s\.?\s?p\.?\s?a|spa)\b\.?`)
)

// NormName lower-cases a name and strips accents, punctuation and legal
// forms. "" means nothing left.
func NormName(value string) string {
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range norm.NFKD.String(value) {
		if r < 128 {
			b.WriteRune(r)
		} else if r == '’' {
			b.WriteRune(' ')
		}
	}
	s := legal.ReplaceAllString(strings.ToLower(b.String()), " ")
	s = strings.NewReplacer("&", " ", ".", " ", "-", " ", "_", " ", "/", " ", "'", " ", ",", " ", ";", " ").Replace(s)
	s = nonAlnum.ReplaceAllString(s, " ")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// Words that say nothing about which office it is.
var generic = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`poste posta italiane italiana ufficio uffici postale postali filiale succursale centro centrale
		agenzia sportello postamat bancoposta banco atm di del della dello dei delle degli d de da la le lo l il i gli e ed al alla
		in a n nr num con per the post office postamt ut up via viale piazza corso san santa sant santo s ss`) {
		generic[w] = true
	}
}

func nameWords(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(NormName(s)) {
		if !generic[w] {
			m[w] = true
		}
	}
	return m
}

// overlap is the share of the shorter name found in the other one.
func overlap(a, b map[string]bool) float64 {
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return float64(n) / float64(min(len(a), len(b)))
}

var (
	streetTypes = map[string]bool{"via": true, "viale": true, "piazza": true, "piazzale": true, "piazzetta": true, "corso": true,
		"largo": true, "strada": true, "vicolo": true, "localita": true, "contrada": true, "frazione": true, "borgo": true,
		"vle": true, "pza": true, "pzza": true, "cso": true, "str": true, "loc": true, "fraz": true, "lungomare": true, "snc": true}
	firstNumber = regexp.MustCompile(`\d+`)
	addrSplit   = regexp.MustCompile(`^(.*?)[\s,]+(\d+.*)$`)
)

// AddressKey is an address without case, accents and street type, to tell
// whether two places have the same one.
func AddressKey(addr string) string {
	var out []string
	for _, w := range strings.Fields(NormName(addr)) {
		if !streetTypes[w] {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// sameAddress compares street (its last word: the first names are often cut)
// and the first house number. ok is false when one of them has no full address.
func sameAddress(poste, osm Tags) (same, ok bool) {
	street, number := str(osm["addr:street"]), str(osm["addr:housenumber"])
	m := addrSplit.FindStringSubmatch(str(poste["@indirizzo"]))
	if street == "" || number == "" || m == nil {
		return false, false
	}
	a, b := strings.Fields(AddressKey(m[1])), strings.Fields(AddressKey(street))
	if len(a) == 0 || len(b) == 0 {
		return false, false
	}
	return a[len(a)-1] == b[len(b)-1] && firstNumber.FindString(m[2]) == firstNumber.FindString(number), true
}

// Similarity says how much name and address agree: 1.0 for the same address
// or the same name, 0.0 for nothing in common, nil when there is nothing to compare.
func Similarity(poste, osm Tags) *float64 {
	one, best := 1.0, -1.0
	if same, ok := sameAddress(poste, osm); ok {
		if same {
			return &one
		}
		best = 0
	}
	if pw := nameWords(str(poste["@nome"])); len(pw) > 0 {
		for _, k := range []string{"name", "branch", "official_name", "alt_name"} {
			if ow := nameWords(str(osm[k])); len(ow) > 0 {
				best = math.Max(best, overlap(pw, ow))
			}
		}
	}
	if best < 0 {
		return nil
	}
	return &best
}

// Compared are the keys compared with OSM. What Poste says about ATM and
// Wi-Fi is only shown.
var Compared = map[string][]string{
	Ufficio:  {"operator", "ref", "phone", "opening_hours"},
	Cassetta: {"operator", "ref", "collection_times"},
	Locker:   {"brand", "operator", "ref", "opening_hours"},
	// The name, phone and hours in the list are those of the shop, or of the
	// counter: not compared with the ones of the shop on OSM.
	Ritiro: {"post_office", "post_office:brand", "post_office:parcel_pickup", "post_office:parcel_from", "post_office:parcel_to",
		"brand", "phone", "opening_hours"},
}

var notDigit = regexp.MustCompile(`\D`)

func phoneDigits(s string) string {
	d := strings.TrimPrefix(notDigit.ReplaceAllString(s, ""), "00")
	if strings.HasPrefix(strings.TrimSpace(s), "+") || strings.HasPrefix(strings.TrimSpace(s), "00") {
		d = strings.TrimPrefix(d, "39")
	}
	return d
}

// CompareValue returns "same", "equiv" (same meaning, written differently),
// "conflict", or "unknown" when OSM's value is too rich to be compared. skip
// lists the weekdays whose hours are not to be trusted.
func CompareValue(net, key, pv, ov, skip string) string {
	if strings.TrimSpace(pv) == strings.TrimSpace(ov) {
		return "same"
	}
	switch key {
	case "operator", "brand", "post_office:brand":
		if contains(Nets(Tags{"operator": ov}), net) {
			return "equiv"
		}
		if key == "post_office:brand" {
			return "missing" // of other couriers: this one is to be added
		}
	case "post_office":
		return "equiv" // some postal service, with another word
	case "post_office:parcel_pickup", "post_office:parcel_from", "post_office:parcel_to":
		switch { // "yes", or the list of the couriers
		case ov == "no":
			return "conflict"
		case ov == "yes" || contains(Nets(Tags{"operator": ov}), net):
			return "equiv"
		}
		return "missing"
	case "ref":
		if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(pv) + `\b`).MatchString(ov) {
			return "equiv"
		}
	case "phone":
		for _, p := range splitValues(ov) {
			if phoneDigits(p) == phoneDigits(pv) {
				return "equiv"
			}
		}
	case "opening_hours", "collection_times":
		parse := hours.Opening
		if key == "collection_times" {
			parse = hours.Collection
		}
		a, ok1 := parse(pv)
		b, ok2 := parse(ov)
		if !ok1 || !ok2 {
			return "unknown"
		}
		if hours.Same(a, b, skip) {
			return "equiv"
		}
	}
	return "conflict"
}

// osmValue reads a tag, also where OSM has it under another key.
func osmValue(osm Tags, key string) string {
	if v := str(osm[key]); v != "" {
		return v
	}
	switch key {
	case "phone":
		return str(osm["contact:phone"])
	case "ref": // the label of an Amazon locker, written elsewhere
		for _, c := range Codes(OSMKind(osm), osm) {
			if label, ok := strings.CutPrefix(c, "amz:"); ok {
				return label
			}
		}
	case "post_office:parcel_pickup":
		return str(osm["parcel_pickup"])
	case "post_office:parcel_from":
		return str(osm["parcel_mail_in"])
	}
	return ""
}

// Diff maps each key that is not identical to [poste_value, osm_value, state].
type Diff map[string][3]any

// TagCheck compares the tags of a place with the OSM tags and returns the
// status ("ok", "missing" or "conflict") and the differences.
func TagCheck(kind, net string, poste, osm Tags) (string, Diff) {
	diff := Diff{}
	status := "ok"
	for _, k := range Compared[kind] {
		pv := str(poste[k])
		if pv == "" {
			continue
		}
		var ov any
		st := "missing"
		if v := osmValue(osm, k); v != "" {
			ov = v
			if st = CompareValue(net, k, pv, v, str(poste["@incerti"])); st == "same" {
				continue
			}
		}
		if st == "missing" && kind == Locker && k == "opening_hours" && pv == "24/7" {
			continue // the usual hours of a locker, not needed on OSM
		}
		diff[k] = [3]any{pv, ov, st}
		if st == "conflict" || st == "missing" && status == "ok" {
			status = st
		}
	}
	return status, diff
}

// Cand is one possible pair.
type Cand struct {
	ID     string
	OSM    OSMKey
	Kind   string
	Host   bool // the shop of a pickup point, without its service on OSM
	Dist   float64
	Sim    *float64
	Ref    bool
	Approx bool // the position of Poste is approximate or missing
	Owner  int
	Score  float64
}

// OSMKey identifies an OSM object.
type OSMKey struct {
	Type string
	ID   int64
}

// Radii are the distances of the match types of a kind, in metres.
type Radii struct{ Near, Same, Match float64 }

// ScorePair combines distance, similarity, owner and code into one score.
func ScorePair(c Cand, r Radii) float64 {
	if c.Host { // never before an object with the service
		return pyval.Round(*c.Sim-1, 4)
	}
	s := 0.5 * 0.5
	if c.Sim != nil {
		s = 0.5 * *c.Sim
	}
	s += 0.5 * math.Max(0, 1-c.Dist/r.Match)
	if c.Owner == Ours {
		s += 0.05
	}
	if c.Ref {
		s += 4
	}
	return pyval.Round(s, 4)
}

// Classify returns the match type, or "" if the candidate is not a match.
func Classify(c Cand, r Radii) string {
	alike := c.Sim != nil && *c.Sim >= 0.5
	switch {
	case c.Ref:
		return "ref"
	case c.Host:
		return "host"
	case c.Owner == OfOthers, c.Kind == Locker && c.Owner != Ours && c.Dist > r.Near, c.Kind == Ritiro && c.Owner != Ours:
		return ""
	case c.Approx:
		if alike && c.Dist <= r.Match {
			return "probable"
		}
	case c.Dist <= r.Near:
		return "near"
	case c.Kind != Ufficio && c.Dist <= r.Match,
		(c.Owner == Ours || c.Sim == nil) && c.Dist <= r.Same,
		alike && c.Dist <= r.Match:
		return "probable"
	}
	return ""
}

// str is the text of a tag value, "" for a missing one.
func str(v any) string {
	if v == nil {
		return ""
	}
	return pyval.Str(v)
}
