package conflate

import (
	"strings"
	"testing"
)

func TestNets(t *testing.T) {
	for _, c := range []struct {
		osm  Tags
		want string
	}{
		{Tags{"amenity": "parcel_locker", "brand": "InPost"}, "inpost"},
		{Tags{"amenity": "parcel_locker", "operator": "Amazon", "name": "Amazon Locker - rocco"}, "amazon"},
		{Tags{"amenity": "parcel_locker", "name": "Amazon Hub Locker"}, "amazon"},
		{Tags{"amenity": "parcel_locker", "operator": "Poste Italiane"}, "poste"},
		{Tags{"amenity": "parcel_locker", "brand": "GLS"}, "altri"},
		{Tags{"amenity": "parcel_locker"}, ""},
		// The brand of a shop is not that of the service.
		{Tags{"shop": "tobacco", "post_office": "post_partner", "brand": "Mondadori"}, ""},
		{Tags{"shop": "tobacco", "post_office": "post_partner", "post_office:brand": "InPost;FedEx;BRT"}, "inpost,fedex,altri"},
		{Tags{"shop": "tobacco", "post_office:parcel_pickup": "Poste Italiane;DHL"}, "poste,altri"},
		{Tags{"shop": "tobacco", "post_office:parcel_pickup": "yes"}, ""},
		{Tags{"office": "courier", "brand": "FedEx"}, "fedex"},
		{Tags{"office": "courier", "name": "SDA Express Courier"}, "altri"},
		{Tags{"office": "courier", "name": "Picenum Trans"}, "altri"},
		{Tags{"office": "courier"}, ""},
	} {
		if got := strings.Join(Nets(c.osm), ","); got != c.want {
			t.Errorf("Nets(%v) = %q, want %q", c.osm, got, c.want)
		}
	}
}

func TestNetCodes(t *testing.T) {
	for _, c := range []struct {
		kind string
		osm  Tags
		want string
	}{
		{Locker, Tags{"brand": "InPost", "ref": "ITSGT17320"}, "inp:ITSGT17320"},
		{Locker, Tags{"brand": "Amazon", "ref": "Rocco"}, "amz:rocco"},
		{Locker, Tags{"operator": "Amazon", "name": "Amazon Locker - abbondazio"}, "amz:abbondazio"},
		{Locker, Tags{"brand": "GLS", "ref": "12"}, ""},
		{Ritiro, Tags{"post_office": "post_partner", "ref": "ITSGT17320", "ref:inpost": "ITRMA00012P"}, "inp:ITRMA00012P"},
	} {
		if got := strings.Join(netCodes(c.kind, c.osm), ","); got != c.want {
			t.Errorf("netCodes(%s, %v) = %q, want %q", c.kind, c.osm, got, c.want)
		}
	}
}

func TestHostScore(t *testing.T) {
	for _, c := range []struct {
		why        string
		place, osm Tags
		dist       float64
		alone, ok  bool
	}{
		{"same name", Tags{"@nome": "Tabaccheria Zio Smoke"}, Tags{"shop": "tobacco", "name": "Zio Smoke"}, 60, false, true},
		{"other name", Tags{"@nome": "Tabaccheria Rossi"}, Tags{"shop": "tobacco", "name": "Tabaccheria Bianchi"}, 5, true, false},
		{"only the type, alone", Tags{"@nome": "Tabaccheria"}, Tags{"shop": "tobacco"}, 10, true, true},
		{"only the type, one of two", Tags{"@nome": "Tabaccheria"}, Tags{"shop": "tobacco"}, 10, false, false},
		{"only the type, far", Tags{"@nome": "Tabaccheria"}, Tags{"shop": "tobacco"}, 80, true, false},
		{"another type", Tags{"@nome": "Edicola"}, Tags{"shop": "tobacco"}, 5, true, false},
		{"type and address", Tags{"@nome": "Edicola", "@indirizzo": "Via Roma 12"}, Tags{"shop": "newsagent", "addr:street": "Via Roma", "addr:housenumber": "12"}, 80, false, true},
		{"half of the name, other address", Tags{"@nome": "Idraulica Gazometro", "@indirizzo": "Via del Gazometro 19"}, Tags{"shop": "bicycle", "name": "Ciclofficina Gazometro", "addr:street": "Via Caboto", "addr:housenumber": "15"}, 90, true, false},
		{"the shopping centre", Tags{"@nome": "Edicola Olgiata"}, Tags{"shop": "mall", "name": "Centro Commerciale Olgiata"}, 17, true, false},
		{"too far", Tags{"@nome": "Zio Smoke"}, Tags{"shop": "tobacco", "name": "Zio Smoke"}, 200, true, false},
	} {
		if got := HostScore(c.place, c.osm, c.dist, 150, c.alone); (got > 0) != c.ok {
			t.Errorf("%s: %v", c.why, got)
		}
	}
	got := pickHosts(Tags{"@nome": "Tabaccheria"}, []Host{{Type: "n", ID: 1, Dist: 10, Tags: Tags{"shop": "tobacco"}}, {Type: "n", ID: 2, Dist: 30, Tags: Tags{"shop": "tobacco"}}}, 150)
	if len(got) != 0 {
		t.Errorf("one of two tobacconists taken: %v", got)
	}
}

func TestReadNearby(t *testing.T) {
	got := map[string]int{}
	err := readNearby(strings.NewReader(`{"extract":"x","results":{"a":[{"osm_type":"n","osm_id":5,"distance_m":12.5,"tags":{"shop":"tobacco"}}],"b":[]}}`),
		func(id string, h []Host) { got[id] = len(h) })
	if err != nil || got["a"] != 1 || len(got) != 2 {
		t.Error(got, err)
	}
}
