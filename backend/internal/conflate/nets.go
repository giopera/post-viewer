package conflate

import (
	"regexp"
	"strings"
)

// Networks a place belongs to. Altri is every other courier: their places are
// shown from OSM, there is no list to compare them with.
const (
	Poste   = "poste"
	InPost  = "inpost"
	Amazon  = "amazon"
	FedEx   = "fedex"
	Kipoint = "kipoint"
	Altri   = "altri"
)

// netRe finds the networks other than Poste in a normalised name.
var netRe = []struct {
	net string
	re  *regexp.Regexp
}{
	{InPost, regexp.MustCompile(`\bin ?post\b`)},
	{Amazon, regexp.MustCompile(`\bamazon\b`)},
	{FedEx, regexp.MustCompile(`\b(fedex|fed ex|tnt)\b`)},
	{Kipoint, regexp.MustCompile(`\bkipoint\b`)},
}

var netWikidata = map[string]string{"Q3182097": InPost, "Q16974764": Amazon, "Q3884": Amazon, "Q100274430": Amazon, "Q459477": FedEx, "Q115309531": Kipoint,
	"Q495026": Poste, "Q110748322": Poste}

// serviceKeys say whose locker or pickup point an object is.
var serviceKeys = []string{"post_office:brand", "post_office:service_provider", "brand", "operator", "network"}

// Nets are the networks an OSM locker or pickup point works for, Altri
// included; none when OSM does not say. A shop can work for several.
func Nets(osm Tags) []string {
	var out []string
	add := func(n string) {
		if !contains(out, n) {
			out = append(out, n)
		}
	}
	read := func(v string) {
		n := NormName(v)
		if n == "" {
			return
		}
		before := len(out)
		for _, x := range netRe {
			if x.re.MatchString(n) {
				add(x.net)
			}
		}
		if othersRe.MatchString(n) && len(out) == before {
			add(Altri)
		} else if posteRe.MatchString(n) {
			add(Poste)
		}
	}
	for _, k := range []string{"post_office:parcel_pickup", "post_office:parcel_from", "post_office:parcel_to"} {
		if v := str(osm[k]); v != "yes" && v != "no" { // the couriers, instead of "yes"
			for _, v := range splitValues(v) {
				read(v)
			}
		}
	}
	keys := serviceKeys
	if IsPartner(osm) && str(osm["office"]) != "courier" {
		keys = keys[:2] // brand and operator are those of the shop
	}
	for _, k := range keys {
		for _, v := range splitValues(osm[k]) {
			read(v)
		}
		for _, q := range splitValues(osm[k+":wikidata"]) {
			if n := netWikidata[q]; n != "" {
				add(n)
			}
		}
	}
	if len(out) == 0 && len(keys) > 2 {
		read(str(osm["name"]))
	}
	named := str(osm["operator"]) + str(osm["brand"])
	if str(osm["office"]) == "courier" { // a courier of its own
		named += str(osm["name"])
	}
	if len(out) == 0 && named != "" && len(keys) > 2 {
		add(Altri)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// IsPartner tells a shop that OSM says handles parcels or letters for somebody.
func IsPartner(osm Tags) bool {
	switch str(osm["amenity"]) {
	case "post_office", "post_box", "parcel_locker":
		return false
	}
	return str(osm["post_office"]) != "" && str(osm["post_office"]) != "no" || str(osm["post_office:brand"]) != "" ||
		str(osm["post_office:service_provider"]) != "" || str(osm["parcel_pickup"]) != "" && str(osm["parcel_pickup"]) != "no" ||
		str(osm["post_office:parcel_pickup"]) != "" && str(osm["post_office:parcel_pickup"]) != "no"
}

var (
	inpostCode  = regexp.MustCompile(`\bIT[A-Z]{3}\d{3,}[A-Z]*\b`)
	amazonLabel = regexp.MustCompile(`^[a-z]{3,}$`)
)

// netCodes are the codes of a locker or pickup point on OSM, one list per network.
func netCodes(kind string, osm Tags) []string {
	var out []string
	ref := str(osm["ref"])
	if kind == Ritiro {
		ref = "" // the reference of the shop, not of the service
	}
	for _, v := range []string{ref, str(osm["ref:inpost"]), str(osm["ref:InPost"])} {
		for _, c := range inpostCode.FindAllString(strings.ToUpper(v), -1) {
			out = append(out, "inp:"+c)
		}
	}
	for _, v := range splitValues(osm["ref:fedex"]) {
		out = append(out, "fdx:"+strings.ToUpper(v))
	}
	if kind != Locker {
		return out
	}
	switch nets := Nets(osm); {
	case contains(nets, Amazon):
		// The label of the locker, a word: in ref, branch or at the end of the name.
		name := str(osm["name"])
		if i := strings.LastIndex(name, "-"); i >= 0 {
			name = name[i+1:]
		} else {
			name = ""
		}
		for _, v := range []string{ref, str(osm["branch"]), name} {
			if v = strings.ToLower(strings.TrimSpace(v)); amazonLabel.MatchString(v) && !contains(out, "amz:"+v) {
				out = append(out, "amz:"+v)
			}
		}
	case contains(nets, Poste):
		for _, v := range splitValues(ref) {
			out = append(out, "loc:"+strings.ToUpper(v))
		}
	}
	return out
}

// PlaceCode is the code under which OSM would have a place: its identifier,
// but for the lockers of Amazon, known by the word on their label.
func PlaceCode(id, net string, tags Tags) string {
	if net == Amazon {
		return "amz:" + strings.ToLower(str(tags["ref"]))
	}
	return id
}

// ---- shops that host a pickup point ----------------------------------------

// shopTypes are the words for a type of shop, and what OSM calls it.
var shopTypes = map[string]string{}

// shopGeneric are other words that do not tell a shop from the next one.
var shopGeneric = map[string]bool{}

func init() {
	for osm, words := range map[string]string{
		"tobacco":       "tabaccheria tabaccherie tabacchi tabacchino tabacco tabaccaio",
		"newsagent":     "edicola edicole giornali giornalaio",
		"stationery":    "cartoleria cartolibreria cartolibrerie cartolerie",
		"books":         "libreria",
		"bar":           "bar caffe caffetteria cafe",
		"pharmacy":      "farmacia parafarmacia",
		"hardware":      "ferramenta",
		"convenience":   "alimentari minimarket market",
		"laundry":       "lavanderia lavasecco",
		"copyshop":      "copisteria copy",
		"optician":      "ottica",
		"florist":       "fioraio fiori",
		"fuel":          "distributore",
		"travel_agency": "viaggi",
	} {
		for _, w := range strings.Fields(words) {
			shopTypes[w] = osm
		}
	}
	for _, w := range strings.Fields(`presso punto point service services servizi servizio multiservizi centro store shop negozio agenzia ricevitoria
		lotto rivendita riv solo ritiro non srl srls sas snc spa ditta impresa individuale societa cooperativa soc coop nuova nuovo
		poste posta postale postali private privata privati spedizioni express italia italiana the and`) {
		shopGeneric[w] = true
	}
}

// shopName splits a name into its own words and the types of shop it names.
func shopName(s string) (words map[string]bool, types map[string]bool) {
	words, types = map[string]bool{}, map[string]bool{}
	for _, w := range strings.Fields(NormName(s)) {
		if t := shopTypes[w]; t != "" {
			types[t] = true
		} else if len(w) > 2 && !shopGeneric[w] && !generic[w] {
			words[w] = true
		}
	}
	return words, types
}

// ShopType is the type of an OSM shop, with the words of shopTypes.
func ShopType(osm Tags) string {
	for _, k := range []string{"shop", "amenity"} {
		switch v := str(osm[k]); v {
		case "":
		case "cafe", "pub", "ice_cream":
			return "bar"
		case "supermarket":
			return "convenience"
		case "dry_cleaning":
			return "laundry"
		default:
			return v
		}
	}
	return ""
}

// HostNames compares the shop in a courier's list with an OSM shop: the share
// of their own words in common, or -1 if one has none to compare.
func HostNames(place, osm Tags) float64 {
	pw, _ := shopName(str(place["@nome"]))
	best := -1.0
	if len(pw) == 0 {
		return best
	}
	for _, k := range []string{"name", "brand", "operator", "official_name", "alt_name"} {
		if ow, _ := shopName(str(osm[k])); len(ow) > 0 {
			best = max(best, overlap(pw, ow))
		}
	}
	return best
}

// Distances of a shop from the position in the courier's list, in metres.
const (
	hostTypeM    = 40  // same type of shop, no name to compare
	hostAddressM = 100 // same type and same address
	hostAloneM   = 60  // no other shop of the type this near
)

// HostScore says how sure it is that an OSM shop is the one in a courier's
// list, from 0 (it is not). alone: no other shop of its type is that near.
func HostScore(place, osm Tags, dist, maxDist float64, alone bool) float64 {
	names := HostNames(place, osm)
	if dist > maxDist || names >= 0 && names < 0.5 {
		return 0
	}
	typ := ShopType(osm)
	if typ == "mall" { // the building, not the shop
		return 0
	}
	near := 1 - dist/maxDist
	same, known := sameAddress(place, osm)
	if names >= 0.5 {
		if names < 1 && known && !same { // half of the name at another address
			return 0
		}
		return 0.5*names + 0.5*near
	}
	_, types := shopName(str(place["@nome"]))
	if !types[typ] {
		return 0
	}
	switch {
	case known && same && dist <= hostAddressM:
		return 0.4 + 0.5*near
	case known && !same:
		return 0
	case alone && dist <= hostTypeM:
		return 0.2 + 0.5*near
	}
	return 0
}
