package poste

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/giopera/post-viewer/backend/internal/conflate"
)

func source(key string) Source {
	for _, s := range Sources {
		if s.Key == key {
			return s
		}
	}
	panic("no list " + key)
}

func check(t *testing.T, got conflate.Tags, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestParseInPost(t *testing.T) {
	read := func(s string) (Source, Place, bool) {
		var p inpostPoint
		if err := json.Unmarshal([]byte(s), &p); err != nil {
			t.Fatal(err)
		}
		return parseInPost(p)
	}
	src, p, ok := read(`{"name":"ITTSI07616P","type":["pok","pop"],"status":"Operating","location":{"longitude":11.31855,"latitude":43.33038},
		"location_description":"presso Sigaretta Elettronica","functions":["parcel_collect","parcel_send"],"location_247":false,
		"address_details":{"city":"Siena","province":"SI","post_code":"53100","street":"Viale Cavour","building_number":"82/84"},
		"operating_hours_extended":{"customer":{"monday":[{"start":600,"end":1200}],"saturday":[{"start":600,"end":780},{"start":960,"end":1200}],"sunday":[]}}}`)
	if !ok || src.Key != "inpost_ritiro" || p.ID != "inp:ITTSI07616P" || p.Kind != conflate.Ritiro || !p.HasGeom || p.Lon != 11.31855 {
		t.Errorf("%v %+v %v", src, p, ok)
	}
	check(t, p.Tags, map[string]any{"post_office": "post_partner", "post_office:brand": "InPost", "ref:inpost": "ITTSI07616P", "@nome": "Sigaretta Elettronica",
		"@indirizzo": "Viale Cavour 82/84", "@citta": "Siena", "post_office:opening_hours": "Mo 10:00-20:00; Sa 10:00-13:00,16:00-20:00", "opening_hours": nil})
	src, p, ok = read(`{"name":"ITRMA17320","type":["parcel_locker"],"status":"Operating","location":{"longitude":12.5,"latitude":41.9},"functions":["parcel_collect"],"location_247":true}`)
	if !ok || src.Key != "inpost_locker" || p.Kind != conflate.Locker {
		t.Errorf("%v %+v %v", src, p, ok)
	}
	check(t, p.Tags, map[string]any{"amenity": "parcel_locker", "brand": "InPost", "ref": "ITRMA17320", "opening_hours": "24/7"})
	for _, s := range []string{`{"name":"X","type":["pop"],"status":"Disabled","functions":["parcel_collect"]}`, `{"name":"X","type":["pop"],"status":"Operating","functions":["parcel_send"]}`} {
		if _, _, ok := read(s); ok {
			t.Errorf("read %s", s)
		}
	}
}

func TestParseFedEx(t *testing.T) {
	read := func(s string) (Place, bool) {
		var p fedexPoint
		if err := json.Unmarshal([]byte(s), &p); err != nil {
			t.Fatal(err)
		}
		return parseFedEx(p)
	}
	p, ok := read(`{"profile":{"meta":{"id":"TFCKF"},"address":{"city":"Rome","countryCode":"IT","line1":"VIALE ABRUZZO 54","postalCode":"00100"},
		"c_companyName":"Rm033 - Zio Smoke","c_locationSubType":"CN","c_locatorPickup":true,"c_isDropOffLocation":true,"closed":false,
		"yextDisplayCoordinate":{"lat":42.355886,"long":14.138517},
		"hours":{"normalHours":[{"day":"MONDAY","intervals":[{"start":930,"end":1230},{"start":1600,"end":1930}]},{"day":"SUNDAY","intervals":[]}]}}}`)
	if !ok || p.ID != "fdx:TFCKF" || p.Kind != conflate.Ritiro || !p.HasGeom {
		t.Errorf("%+v %v", p, ok)
	}
	check(t, p.Tags, map[string]any{"post_office": "post_partner", "@nome": "Zio Smoke", "@citta": "Roma", "ref:fedex": "TFCKF",
		"post_office:opening_hours": "Mo 09:30-12:30,16:00-19:30"})
	p, ok = read(`{"profile":{"meta":{"id":"MILA"},"address":{"city":"Milan","countryCode":"IT"},"c_locationSubType":"ST","c_locatorPickup":true,"closed":{"isClosed":false}}}`)
	if !ok || p.HasGeom || p.Tags["office"] != "courier" || p.Tags["post_office"] != nil {
		t.Errorf("%+v %v", p, ok)
	}
	for _, s := range []string{`{"profile":{"meta":{"id":"A"},"address":{"countryCode":"IT"},"c_locatorPickup":false}}`,
		`{"profile":{"meta":{"id":"A"},"address":{"countryCode":"IT"},"c_locatorPickup":true,"closed":{"isClosed":true}}}`} {
		if _, ok := read(s); ok {
			t.Errorf("read %s", s)
		}
	}
}

func TestParseATPAmazon(t *testing.T) {
	list, _, err := ParseATP([]byte(`{"type":"FeatureCollection","dataset_attributes":{"spider:collection_time":"2026-12-19T10:00:00"},"features":[
		{"type":"Feature","geometry":{"type":"Point","coordinates":[9.19,45.46]},"properties":{"ref":"X1","name":"Amazon Locker - abbondazio","addr:street_address":"Via Roma 1","addr:city":"Milano","opening_hours":"Mo-Su 00:00-24:00","amenity":"parcel_locker"}}]}`), source("amazon"))
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if c := conflate.PlaceCode(list[0].ID, conflate.Amazon, list[0].Tags); c != "amz:abbondazio" || list[0].Kind != conflate.Locker || list[0].Tags["opening_hours"] != "24/7" {
		t.Errorf("%s %+v", c, list[0])
	}
}

func TestParseATPEmpty(t *testing.T) {
	for _, b := range []string{"", "\n", `{"type":"FeatureCollection","features":[]}`} {
		if _, _, err := ParseATP([]byte(b), source("ufficio")); !errors.Is(err, errNoPlaces) {
			t.Errorf("%q: %v", b, err)
		}
	}
	if _, _, err := ParseATP([]byte(`{"type":"FeatureColl`), source("ufficio")); err == nil || errors.Is(err, errNoPlaces) {
		t.Errorf("truncated file: %v", err)
	}
}
