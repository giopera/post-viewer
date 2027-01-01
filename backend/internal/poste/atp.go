package poste

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/hours"
	"github.com/giopera/post-viewer/backend/internal/netx"
)

// errNoPlaces is the answer of a run in which the spider collected nothing:
// All The Places then publishes an empty file.
var errNoPlaces = errors.New("the spider collected nothing in this run")

func fetch(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 10 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.Do(req)
		if err != nil {
			last = err
			continue
		}
		if last = netx.Check(resp); last != nil {
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		return b, nil
	}
	return nil, fmt.Errorf("%s: %w", u, last)
}

// fetchATP reads a kind as collected by the latest run of All The Places.
func fetchATP(ctx context.Context, cfg *config.Config, src Source) ([]Place, time.Time, error) {
	c := netx.Client(cfg.UserAgent, 5*time.Minute)
	b, err := fetch(ctx, c, cfg.ATPLatestURL)
	if err != nil {
		return nil, time.Time{}, err
	}
	var run struct {
		OutputURL string `json:"output_url"`
	}
	if err := json.Unmarshal(b, &run); err != nil || !strings.HasSuffix(run.OutputURL, "/output.zip") {
		return nil, time.Time{}, fmt.Errorf("%s: no output_url (%v)", cfg.ATPLatestURL, err)
	}
	b, err = fetch(ctx, c, strings.TrimSuffix(run.OutputURL, ".zip")+"/"+src.Spider+".geojson")
	if err != nil {
		return nil, time.Time{}, err
	}
	return ParseATP(b, src)
}

// ParseATP reads the GeoJSON file of a spider and the day it was collected.
func ParseATP(b []byte, src Source) ([]Place, time.Time, error) {
	var fc struct {
		Attr struct {
			At string `json:"spider:collection_time"`
		} `json:"dataset_attributes"`
		Features []struct {
			Properties map[string]any `json:"properties"`
			Geometry   *struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, time.Time{}, errNoPlaces
	}
	if err := json.Unmarshal(b, &fc); err != nil {
		return nil, time.Time{}, err
	}
	if len(fc.Features) == 0 {
		return nil, time.Time{}, errNoPlaces
	}
	at, err := time.Parse("2006-01-02T15:04:05", strings.SplitN(fc.Attr.At, ".", 2)[0])
	if err != nil {
		return nil, at, fmt.Errorf("collection time of %s: %w", src.Spider, err)
	}
	var out []Place
	for _, f := range fc.Features {
		s := func(k string) string { v, _ := f.Properties[k].(string); return strings.TrimSpace(v) }
		ref := s("ref")
		if ref == "" {
			continue
		}
		p := Place{ID: src.Prefix + ref, Kind: src.Kind, Tags: baseTags(src)}
		if f.Geometry != nil && len(f.Geometry.Coordinates) == 2 {
			c := f.Geometry.Coordinates
			p.Lon, p.Lat, p.HasGeom = position(strconv.FormatFloat(c[1], 'f', -1, 64), strconv.FormatFloat(c[0], 'f', -1, 64))
		}
		t := p.Tags
		t["ref"] = ref
		set(t, "@nome", s("branch"))
		set(t, "@indirizzo", s("addr:street_address"))
		set(t, "@citta", s("addr:city"))
		set(t, "@cap", s("addr:postcode"))
		set(t, "@provincia", s("addr:province"))
		set(t, "phone", Phone(s("phone")))
		set(t, "collection_times", s("collection_times"))
		set(t, "atm", s("atm"))
		set(t, "website", s("website"))
		set(t, "internet_access", s("internet_access"))
		uncertain := ""
		if src.Net == conflate.Poste { // the hours of one week
			uncertain = hours.UncertainDays(at)
		}
		if w, ok := hours.Opening(s("opening_hours")); ok {
			setHours(t, w, uncertain)
		}
		if src.Net == conflate.Amazon { // known by the word on its label
			_, label, _ := strings.Cut(s("name"), " - ")
			if label = strings.TrimSpace(label); label == "" {
				continue
			}
			t["@codice"], t["ref"] = ref, label
		}
		out = append(out, p)
	}
	return out, at, nil
}
