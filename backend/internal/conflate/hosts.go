package conflate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/netx"
	"github.com/giopera/post-viewer/backend/internal/pyval"
)

// The shops of OSM are too many to follow (some 400,000 in Italy) for the few
// thousand that host a pickup point. The OSM updater looks for them around the
// pickup points in the extract it keeps, at most a week old. The shops that OSM
// already gives a postal service come from the live feed instead.

// hostModel: bump when the filters or the rules of HostScore change.
const hostModel = "2"

var (
	hostFilters = []string{"nwr/shop", "nwr/craft",
		"nwr/amenity=bar,cafe,pub,restaurant,fast_food,ice_cream,fuel,pharmacy,internet_cafe,payment_centre,money_transfer,post_office,car_wash,coworking_space",
		"nwr/office=courier,company,telecommunication,travel_agent,insurance,accountant,tax_advisor,estate_agent,coworking,it,logistics"}
	hostTags = []string{"name", "brand", "operator", "official_name", "alt_name", "shop", "amenity", "office", "craft",
		"addr:street", "addr:housenumber", "addr:city", "addr:postcode", "opening_hours", "phone", "contact:phone", "website"}
)

// Host is an OSM shop that looks like the one of a pickup point.
type Host struct {
	Type  string  `json:"t"`
	ID    int64   `json:"id"`
	Dist  float64 `json:"d"`
	Score float64 `json:"s"`
	Tags  Tags    `json:"tags"`
}

// pickHosts scores the shops around a place and keeps the best ones.
func pickHosts(place Tags, around []Host, maxDist float64) []Host {
	near := map[string]int{} // shops of each type close by
	for _, h := range around {
		if t := ShopType(h.Tags); h.Dist <= hostAloneM && t != "" {
			near[t]++
		}
	}
	out := []Host{}
	for _, h := range around {
		if h.Score = pyval.Round(HostScore(place, h.Tags, h.Dist, maxDist, near[ShopType(h.Tags)] == 1), 4); h.Score > 0 {
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out[:min(len(out), 3)]
}

// FindHosts asks the updater for the shops around the pickup points that are
// new, changed or not checked for HostRefreshDays. It returns how many.
func FindHosts(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) (int, error) {
	const asked = `concat_ws('|', '` + hostModel + `', p.tags->>'@nome', p.tags->>'@indirizzo', ST_AsText(p.geom, 5))`
	rows, err := pool.Query(ctx, `
		SELECT p.id, ST_X(p.geom), ST_Y(p.geom), p.tags, `+asked+` FROM poste_point p
		LEFT JOIN host_lookup h ON h.place_id = p.id
		WHERE p.kind = $1 AND p.geom IS NOT NULL AND p.tags ? 'post_office'
		  AND (h.place_id IS NULL OR h.asked <> `+asked+` OR h.checked_at < now() - make_interval(days => $2))`, Ritiro, cfg.HostRefreshDays)
	if err != nil {
		return 0, err
	}
	type point struct {
		ID  string  `json:"id"`
		Lon float64 `json:"lon"`
		Lat float64 `json:"lat"`
	}
	type about struct {
		tags  Tags
		asked string
	}
	var pts []point
	places := map[string]about{}
	var p point
	var raw []byte
	var a about
	if _, err := pgx.ForEachRow(rows, []any{&p.ID, &p.Lon, &p.Lat, &raw, &a.asked}, func() error {
		var err error
		a.tags, err = pyval.DecodeTags(raw)
		pts = append(pts, p)
		places[p.ID] = a
		return err
	}); err != nil {
		return 0, err
	}
	if len(pts) == 0 {
		return 0, nil
	}

	t0 := time.Now()
	body, _ := json.Marshal(map[string]any{"points": pts, "radius_m": cfg.PickupMatchM, "filters": hostFilters, "tags": hostTags})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(cfg.UpdaterURL, "/")+"/v1/nearby", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.UpdaterToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.UpdaterToken)
	}
	resp, err := netx.Client(cfg.UserAgent, 30*time.Minute).Do(req)
	if err != nil {
		return 0, err
	}
	if err := netx.Check(resp); err != nil {
		return 0, fmt.Errorf("shops near the pickup points: %w", err)
	}
	defer resp.Body.Close()
	src := make([][]any, 0, len(pts))
	found := 0
	save := func(id string, around []Host) {
		hosts := pickHosts(places[id].tags, around, cfg.PickupMatchM)
		if len(hosts) > 0 {
			found++
		}
		b, _ := json.Marshal(hosts)
		src = append(src, []any{id, places[id].asked, string(b)})
		delete(places, id)
	}
	if err := readNearby(resp.Body, save); err != nil {
		return 0, fmt.Errorf("shops near the pickup points: %w", err)
	}
	for id := range places { // nothing around
		save(id, nil)
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE host_in (place_id text, asked text, hosts jsonb) ON COMMIT DROP"); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"host_in"}, []string{"place_id", "asked", "hosts"}, pgx.CopyFromRows(src)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO host_lookup (place_id, asked, hosts) SELECT place_id, asked, hosts FROM host_in
			ON CONFLICT (place_id) DO UPDATE SET asked = EXCLUDED.asked, hosts = EXCLUDED.hosts, checked_at = now()`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM host_lookup h WHERE NOT EXISTS (SELECT 1 FROM poste_point p WHERE p.id = h.place_id)"); err != nil {
			return err
		}
		return db.MarkDirty(ctx, tx, "hosts")
	})
	if err != nil {
		return 0, err
	}
	slog.Info("shops near the pickup points looked up", "places", len(pts), "with_a_shop", found, "seconds", pyval.Round(time.Since(t0).Seconds(), 1))
	return len(pts), nil
}

// readNearby reads the answer one place at a time: together the shops around
// all of them would take a lot of memory.
func readNearby(r interface{ Read([]byte) (int, error) }, each func(id string, around []Host)) error {
	dec := json.NewDecoder(r)
	for {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if t == "results" {
			break
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("unexpected answer (%v, %v)", t, err)
	}
	for dec.More() {
		id, err := dec.Token()
		if err != nil {
			return err
		}
		var objs []struct {
			Type string  `json:"osm_type"`
			ID   int64   `json:"osm_id"`
			Dist float64 `json:"distance_m"`
			Tags Tags    `json:"tags"`
		}
		if err := dec.Decode(&objs); err != nil {
			return err
		}
		around := make([]Host, len(objs))
		for i, o := range objs {
			around[i] = Host{Type: o.Type, ID: o.ID, Dist: o.Dist, Tags: o.Tags}
		}
		each(id.(string), around)
	}
	return nil
}

// loadHosts reads the shops found for each pickup point.
func loadHosts(ctx context.Context, pool *pgxpool.Pool) (map[string][]Host, error) {
	rows, err := pool.Query(ctx, "SELECT place_id, hosts FROM host_lookup WHERE hosts <> '[]'")
	if err != nil {
		return nil, err
	}
	out := map[string][]Host{}
	var id string
	var raw []byte
	_, err = pgx.ForEachRow(rows, []any{&id, &raw}, func() error {
		var h []Host
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		out[id] = h
		return nil
	})
	return out, err
}
