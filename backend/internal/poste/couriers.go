package poste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/hours"
	"github.com/giopera/post-viewer/backend/internal/netx"
)

// The couriers that publish their points: InPost has an open API with all of
// them, FedEx a store locator that also answers in JSON.
const (
	courierDelay = 500 * time.Millisecond
	maxPages     = 200
	fromInPost   = "inpost.it"
	fromFedEx    = "fedex.com"
)

// Couriers reads the lists of the couriers older than CourierDays.
func Couriers(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) error {
	var errs []error
	for _, c := range []struct {
		name string
		srcs []Source
		read func(context.Context, *config.Config) (map[string][]Place, error)
	}{
		{fromInPost, []Source{inpostLockers, inpostShops}, readInPost},
		{fromFedEx, []Source{fedexShops}, readFedEx},
	} {
		st, err := db.GetMap(ctx, pool, c.srcs[0].State())
		if err != nil {
			return err
		}
		if time.Since(when(st["collected_at"])) < time.Duration(cfg.CourierDays)*24*time.Hour {
			continue
		}
		at := time.Now().UTC()
		lists, err := c.read(ctx, cfg)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
			continue
		}
		for _, src := range c.srcs {
			if err := Store(ctx, cfg, pool, src, lists[src.Key], c.name, at, false); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// jsonTransport asks for JSON where a site has pages and data at one address.
type jsonTransport struct{ rt http.RoundTripper }

func (t jsonTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Accept", "application/json")
	return t.rt.RoundTrip(r)
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(courierDelay):
		return nil
	}
}

// ---- InPost ----------------------------------------------------------------

type inpostPoint struct {
	Name        string   `json:"name"`
	Type        []string `json:"type"`
	Status      string   `json:"status"`
	Functions   []string `json:"functions"`
	Always      bool     `json:"location_247"`
	Description string   `json:"location_description"`
	Hint        string   `json:"location_description_1"`
	Location    struct {
		Lon float64 `json:"longitude"`
		Lat float64 `json:"latitude"`
	} `json:"location"`
	Address struct {
		City     flex `json:"city"`
		Province flex `json:"province"`
		PostCode flex `json:"post_code"`
		Street   flex `json:"street"`
		Number   flex `json:"building_number"`
	} `json:"address_details"`
	Hours struct {
		Customer map[string][]struct{ Start, End int } `json:"customer"`
	} `json:"operating_hours_extended"`
}

func readInPost(ctx context.Context, cfg *config.Config) (map[string][]Place, error) {
	c := netx.Client(cfg.UserAgent, time.Minute)
	out := map[string][]Place{}
	read, total := 0, 0
	for page, pages := 1, 1; page <= pages && page <= maxPages; page++ {
		b, err := fetch(ctx, c, fmt.Sprintf("%s/v1/points?status=Operating&per_page=500&page=%d", cfg.InPostAPI, page))
		if err != nil {
			return nil, err
		}
		var ans struct {
			Count int           `json:"count"`
			Pages int           `json:"total_pages"`
			Items []inpostPoint `json:"items"`
		}
		if err := json.Unmarshal(b, &ans); err != nil {
			return nil, err
		}
		pages, total = ans.Pages, ans.Count
		read += len(ans.Items)
		for _, p := range ans.Items {
			if src, pl, ok := parseInPost(p); ok {
				out[src.Key] = append(out[src.Key], pl)
			}
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
	}
	if float64(read) < 0.98*float64(total) {
		return nil, fmt.Errorf("read %d points of %d", read, total)
	}
	return out, nil
}

var (
	presso   = regexp.MustCompile(`(?i)^\s*(c/o|presso)\s+`)
	inpostWD = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}
)

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// parseInPost reads a point; ok is false when parcels cannot be picked up there.
func parseInPost(p inpostPoint) (Source, Place, bool) {
	if p.Status != "Operating" || p.Name == "" || !has(p.Functions, "parcel_collect") {
		return Source{}, Place{}, false
	}
	src := inpostShops
	if has(p.Type, "parcel_locker") {
		src = inpostLockers
	}
	pl := Place{ID: src.Prefix + p.Name, Kind: src.Kind, Tags: baseTags(src)}
	pl.Lon, pl.Lat, pl.HasGeom = position(strconv.FormatFloat(p.Location.Lat, 'f', -1, 64), strconv.FormatFloat(p.Location.Lon, 'f', -1, 64))
	t := pl.Tags
	hoursKey := "opening_hours"
	if src.Kind == conflate.Locker {
		t["ref"] = p.Name
	} else {
		t["ref:inpost"] = p.Name
		hoursKey = "post_office:opening_hours"
	}
	set(t, "@nome", strings.TrimSpace(presso.ReplaceAllString(p.Description, "")))
	set(t, "@dove", strings.TrimSpace(p.Hint))
	set(t, "@indirizzo", strings.TrimSpace(clean(p.Address.Street)+" "+strings.TrimSuffix(clean(p.Address.Number), "/0")))
	set(t, "@citta", clean(p.Address.City))
	set(t, "@cap", clean(p.Address.PostCode))
	set(t, "@provincia", clean(p.Address.Province))
	if p.Always {
		t[hoursKey] = "24/7"
	} else if p.Hours.Customer != nil {
		var w hours.Week
		for i, d := range inpostWD {
			for _, h := range p.Hours.Customer[d] {
				w.Add(i, h.Start, h.End)
			}
		}
		if w != (hours.Week{}) {
			t[hoursKey] = w.String()
		}
	}
	return src, pl, true
}

// ---- FedEx -----------------------------------------------------------------

type fedexPoint struct {
	Profile struct {
		Meta struct {
			ID string `json:"id"`
		} `json:"meta"`
		Address struct {
			Line1    flex `json:"line1"`
			Line2    flex `json:"line2"`
			City     flex `json:"city"`
			PostCode flex `json:"postalCode"`
			Country  flex `json:"countryCode"`
		} `json:"address"`
		Company  flex `json:"c_companyName"`
		Building flex `json:"c_building"`
		SubType  flex `json:"c_locationSubType"`
		Pickup   bool `json:"c_locatorPickup"`
		DropOff  bool `json:"c_isDropOffLocation"`
		Closed   any  `json:"closed"`
		URL      flex `json:"c_pagesURL"`
		Hours    *struct {
			Normal []struct {
				Day       string `json:"day"`
				Intervals []struct{ Start, End int }
			} `json:"normalHours"`
		} `json:"hours"`
		Position *struct {
			Lat  float64 `json:"lat"`
			Long float64 `json:"long"`
		} `json:"yextDisplayCoordinate"`
	} `json:"profile"`
}

// Types of point in the locator that hand parcels over: branches (1) and shops
// (9). Type 25, some 8,900 shops, only takes parcels in: left out.
var fedexTypes = []string{"1", "9"}

func readFedEx(ctx context.Context, cfg *config.Config) (map[string][]Place, error) {
	c := netx.Client(cfg.UserAgent, time.Minute)
	c.Transport = jsonTransport{c.Transport}
	var out []Place
	for _, typ := range fedexTypes {
		read, total := 0, 1
		for page := 0; read < total && page < maxPages; page++ {
			q := url.Values{"country": {"IT"}, "fdxType": {typ}, "per": {"50"}, "offset": {strconv.Itoa(page * 50)}}
			b, err := fetch(ctx, c, cfg.FedExLocator+"?"+q.Encode())
			if err != nil {
				return nil, err
			}
			var ans struct {
				Response *struct {
					Count    int          `json:"count"`
					Entities []fedexPoint `json:"entities"`
				} `json:"response"`
			}
			if err := json.Unmarshal(b, &ans); err != nil {
				return nil, err
			}
			if ans.Response == nil {
				return nil, errors.New("answer without places")
			}
			total = ans.Response.Count
			if len(ans.Response.Entities) == 0 {
				break
			}
			read += len(ans.Response.Entities)
			for _, p := range ans.Response.Entities {
				if pl, ok := parseFedEx(p); ok {
					out = append(out, pl)
				}
			}
			if err := pause(ctx); err != nil {
				return nil, err
			}
		}
		if float64(read) < 0.98*float64(total) {
			return nil, fmt.Errorf("read %d places of %d (type %s)", read, total, typ)
		}
	}
	slog.Info("FedEx locator read", "places", len(out))
	return map[string][]Place{fedexShops.Key: out}, nil
}

var (
	fedexCode = regexp.MustCompile(`^[A-Z][A-Za-z]{1,3}\d{1,3}\s*-\s*`) // "Rm045 - S.E.C."
	fedexDays = map[string]int{"MONDAY": 0, "TUESDAY": 1, "WEDNESDAY": 2, "THURSDAY": 3, "FRIDAY": 4, "SATURDAY": 5, "SUNDAY": 6}
	// The locator has the large towns in English.
	italian = map[string]string{"Rome": "Roma", "Milan": "Milano", "Turin": "Torino", "Naples": "Napoli", "Florence": "Firenze",
		"Venice": "Venezia", "Genoa": "Genova", "Padua": "Padova", "Syracuse": "Siracusa", "Mantua": "Mantova", "Leghorn": "Livorno"}
)

// parseFedEx reads a place; ok is false when parcels cannot be picked up there.
func parseFedEx(f fedexPoint) (Place, bool) {
	p := f.Profile
	if p.Meta.ID == "" || !p.Pickup || p.Address.Country != "IT" {
		return Place{}, false
	}
	if closed, _ := p.Closed.(map[string]any); closed["isClosed"] == true {
		return Place{}, false
	}
	pl := Place{ID: fedexShops.Prefix + p.Meta.ID, Kind: conflate.Ritiro}
	if p.SubType == "ST" { // a branch of FedEx, not a shop
		pl.Tags = conflate.Tags{"office": "courier", "brand": "FedEx", "brand:wikidata": "Q459477"}
	} else {
		pl.Tags = partnerTags("FedEx OnSite", "", p.DropOff, true)
		name := fedexCode.ReplaceAllString(clean(p.Company), "")
		if name == "" {
			name = clean(p.Building)
		}
		set(pl.Tags, "@nome", name)
	}
	if p.Position != nil {
		pl.Lon, pl.Lat, pl.HasGeom = position(strconv.FormatFloat(p.Position.Lat, 'f', -1, 64), strconv.FormatFloat(p.Position.Long, 'f', -1, 64))
	}
	t := pl.Tags
	t["ref:fedex"] = p.Meta.ID
	set(t, "@indirizzo", clean(p.Address.Line1))
	city := clean(p.Address.City)
	if it := italian[city]; it != "" {
		city = it
	}
	set(t, "@citta", city)
	set(t, "@cap", clean(p.Address.PostCode))
	set(t, "@pagina", clean(p.URL))
	if p.Hours != nil {
		var w hours.Week
		for _, d := range p.Hours.Normal {
			if i, ok := fedexDays[d.Day]; ok {
				for _, h := range d.Intervals { // 930 is 09:30
					w.Add(i, h.Start/100*60+h.Start%100, h.End/100*60+h.End%100)
				}
			}
		}
		if w != (hours.Week{}) {
			key := "post_office:opening_hours"
			if p.SubType == "ST" {
				key = "opening_hours"
			}
			t[key] = w.String()
		}
	}
	return pl, true
}
