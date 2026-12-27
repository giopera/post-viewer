package conflate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/pyval"
)

type posteRow struct {
	kind     string
	net      string
	hasGeom  bool
	approx   bool
	lon, lat float64
	tags     Tags
}

type osmRow struct {
	version  *int32
	lon, lat float64
	tags     Tags
	kind     string
	owner    int      // offices and boxes: against Poste
	nets     []string // lockers and pickup points: whose they are
	noPos    bool     // a shop found by /v1/nearby, that gives no position
}

// ownerFor tells whether an object belongs to a network.
func (o osmRow) ownerFor(net string) int {
	switch {
	case o.kind == Ufficio || o.kind == Cassetta:
		return o.owner
	case contains(o.nets, net):
		return Ours
	case len(o.nets) == 0:
		return Unknown
	}
	return OfOthers
}

// use is an OSM object taken for a network: a shop can work for several.
type use struct {
	k   OSMKey
	net string
}

// haversine gives the distance in metres between two points.
func haversine(lon1, lat1, lon2, lat2 float64) float64 {
	const r = 6371008.8
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lon2-lon1)*math.Pi/180
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// cell is a square of the index of the OSM objects: a bit more than 700 m wide
// at the latitudes of Italy, so 3 x 3 of them hold every candidate.
type cell struct{ x, y int32 }

func cellOf(lon, lat float64) cell {
	return cell{int32(math.Floor(lon * 100)), int32(math.Floor(lat * 100))}
}

// pyFloat is written like Python's json.dumps writes a float (29.0, not 29),
// so the stored JSON stays identical to what the Python version wrote.
type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) { return []byte(pyval.FormatFloat(float64(f))), nil }

// candJSON is one alternative OSM object, as stored in result.candidates.
type candJSON struct {
	OSMType   string   `json:"osm_type"`
	OSMID     int64    `json:"osm_id"`
	Lon       *pyFloat `json:"lon,omitempty"`
	Lat       *pyFloat `json:"lat,omitempty"`
	Name      any      `json:"name"`
	DistanceM pyFloat  `json:"distance_m"`
	Score     pyFloat  `json:"score"`
	Taken     *bool    `json:"taken,omitempty"`
}

type outRow struct {
	id, mtype   string
	tagStatus   *string
	ambiguous   bool
	kind, net   string
	approx      bool
	note        map[string]any
	lon, lat    float64
	posteID     *string
	plon, plat  *float64
	ptags       Tags
	okey        *OSMKey
	version     *int32
	olon, olat  *float64
	otags       Tags
	dist, score *float64
	diff        Diff
	cands       []candJSON
}

// Stats is the summary stored in kv_state["conflation"].
type Stats map[string]any

func jsonOrNil(v any, isNil bool) any {
	if isNil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Run rebuilds the result table in one transaction.
func Run(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) (Stats, error) {
	t0 := time.Now()
	dirty, err := db.GetMap(ctx, pool, "conflation.dirty")
	if err != nil {
		return nil, err
	}
	osmState, err := db.GetMap(ctx, pool, "osm")
	if err != nil {
		return nil, err
	}
	osmTS := osmState["timestamp"] // OSM data this run reflects

	places := map[string]posteRow{}
	rows, err := pool.Query(ctx, `SELECT id, kind, net, geom IS NOT NULL, approx, COALESCE(ST_X(geom), 0), COALESCE(ST_Y(geom), 0), tags
		FROM poste_point ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var order []string
	for rows.Next() {
		var id string
		var r posteRow
		var raw []byte
		if err := rows.Scan(&id, &r.kind, &r.net, &r.hasGeom, &r.approx, &r.lon, &r.lat, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags, err = pyval.DecodeTags(raw); err != nil {
			rows.Close()
			return nil, err
		}
		places[id] = r
		order = append(order, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	osm := map[OSMKey]osmRow{}
	var osmOrder []OSMKey
	grid := map[cell][]OSMKey{}
	byCode := map[string][]OSMKey{} // code in ref on OSM -> objects
	codes := map[string]string{}    // place -> its code
	listed := map[string]bool{}
	for id, p := range places {
		codes[id] = PlaceCode(id, p.net, p.tags)
		listed[codes[id]] = true
	}
	rows, err = pool.Query(ctx, "SELECT osm_type::text, osm_id, version, ST_X(geom), ST_Y(geom), tags FROM osm_station ORDER BY osm_type, osm_id")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k OSMKey
		var r osmRow
		var raw []byte
		if err := rows.Scan(&k.Type, &k.ID, &r.version, &r.lon, &r.lat, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags, err = pyval.DecodeTags(raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.kind = OSMKind(r.tags); r.kind == "" {
			continue
		}
		if r.kind == Locker || r.kind == Ritiro {
			r.nets = Nets(r.tags)
		} else {
			r.owner = Owner(r.tags)
		}
		osm[k] = r
		osmOrder = append(osmOrder, k)
		g := cellOf(r.lon, r.lat)
		grid[g] = append(grid[g], k)
		for _, id := range Codes(r.kind, r.tags) {
			byCode[id] = append(byCode[id], k)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	radii := map[string]Radii{
		Ufficio:  {cfg.OfficeNearM, cfg.OfficeSameM, cfg.OfficeMatchM},
		Cassetta: {cfg.BoxNearM, cfg.BoxMatchM, cfg.BoxMatchM},
		Locker:   {cfg.LockerNearM, cfg.LockerMatchM, cfg.LockerMatchM},
		Ritiro:   {cfg.PickupNearM, cfg.PickupMatchM, cfg.PickupMatchM},
	}
	hosts, err := loadHosts(ctx, pool)
	if err != nil {
		return nil, err
	}
	// The objects carrying the code of a place nearby belong to it. A code of a
	// place far away is a mistake on OSM: the position decides.
	owned := map[OSMKey]string{}
	for _, id := range order {
		p := places[id]
		for _, k := range byCode[codes[id]] {
			if !p.hasGeom || haversine(p.lon, p.lat, osm[k].lon, osm[k].lat) <= cfg.RefRadiusM {
				owned[k] = id
			}
		}
	}

	byPlace := map[string][]*Cand{}
	var all []*Cand
	for _, id := range order {
		p := places[id]
		r := radii[p.kind]
		add := func(k OSMKey, code bool) {
			o := osm[k]
			d := 0.0
			if p.hasGeom {
				d = haversine(p.lon, p.lat, o.lon, o.lat)
			}
			c := &Cand{ID: id, OSM: k, Kind: p.kind, Dist: d, Ref: code, Approx: p.approx || !p.hasGeom, Owner: o.ownerFor(p.net)}
			if p.net == Poste || p.kind == Ritiro { // the lockers of the couriers have the name of the network
				c.Sim = Similarity(p.tags, o.tags)
			}
			c.Score = ScorePair(*c, r)
			byPlace[id] = append(byPlace[id], c)
			all = append(all, c)
		}
		for _, k := range byCode[codes[id]] {
			if owned[k] == id {
				add(k, true)
			}
		}
		if !p.hasGeom {
			continue
		}
		// A pickup point can be in a shop that OSM has without the service.
		host := func(k OSMKey, dist, score float64) {
			c := &Cand{ID: id, OSM: k, Kind: p.kind, Host: true, Dist: dist, Sim: &score}
			c.Score = ScorePair(*c, r)
			byPlace[id] = append(byPlace[id], c)
			all = append(all, c)
		}
		inShop := p.kind == Ritiro && str(p.tags["post_office"]) != ""
		for _, h := range hosts[id] {
			k := OSMKey{h.Type, h.ID}
			if o, ok := osm[k]; ok && !o.noPos {
				continue // in the feed, with fresher tags: below
			}
			osm[k] = osmRow{tags: h.Tags, kind: Ritiro, noPos: true}
			host(k, h.Dist, h.Score)
		}
		g := cellOf(p.lon, p.lat)
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for _, k := range grid[cell{g.x + dx, g.y + dy}] {
					o := osm[k]
					d := haversine(p.lon, p.lat, o.lon, o.lat)
					if d > r.Match {
						continue
					}
					owner := o.ownerFor(p.net)
					if inShop && owner != Ours && (o.kind == Ritiro || o.kind == Ufficio && o.owner == OfOthers) {
						if s := HostScore(p.tags, o.tags, d, r.Match, false); s > 0 {
							host(k, d, s)
						}
						continue
					}
					if o.kind == p.kind && owner != OfOthers && (owned[k] == "" || places[owned[k]].net != p.net) {
						add(k, false)
					}
				}
			}
		}
	}

	// Greedy one-to-one assignment, best score first.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		if all[i].Dist != all[j].Dist {
			return all[i].Dist < all[j].Dist
		}
		return all[i].ID < all[j].ID // the same every run
	})
	usedPlace := map[string]bool{}
	usedOSM := map[use]bool{}
	usedAny := map[OSMKey]bool{}
	type matched struct {
		mtype  string
		c      *Cand
		others []*Cand
	}
	var matches []matched
	for _, c := range all {
		net := places[c.ID].net
		if usedPlace[c.ID] || usedOSM[use{c.OSM, net}] {
			continue
		}
		mtype := Classify(*c, radii[c.Kind])
		if mtype == "" {
			continue
		}
		var close []*Cand
		if mtype == "near" || mtype == "probable" {
			for _, o := range byPlace[c.ID] {
				if o != c && !usedOSM[use{o.OSM, net}] && math.Abs(o.Score-c.Score) < 0.02 && Classify(*o, radii[o.Kind]) != "" {
					close = append(close, o)
				}
			}
		}
		usedPlace[c.ID] = true
		usedOSM[use{c.OSM, net}] = true
		usedAny[c.OSM] = true
		matches = append(matches, matched{mtype, c, close})
	}

	cstate, err := db.GetMap(ctx, pool, "conflation")
	if err != nil {
		return nil, err
	}
	prevGen, _ := pyval.Float(cstate["generation"])
	gen := int(prevGen) + 1

	counts := map[string]int{}
	tagCounts := map[string]int{}
	kindCounts := map[string]int{}
	combos := map[string]int{} // "match|tags|ambiguous|kind|net", as in the clusters
	lists := map[string]int{}  // "kind|net" -> places
	for _, p := range places {
		lists[p.kind+"|"+p.net]++
	}
	nAmbiguous, nApprox := 0, 0
	var out []outRow

	candOf := func(o *Cand, taken *bool) candJSON {
		r := osm[o.OSM]
		var br any
		if v, ok := r.tags["name"]; ok {
			br = v
		}
		c := candJSON{OSMType: o.OSM.Type, OSMID: o.OSM.ID,
			Name: br, DistanceM: pyFloat(pyval.Round(o.Dist, 1)), Score: pyFloat(o.Score), Taken: taken}
		if !r.noPos {
			lon, lat := pyFloat(r.lon), pyFloat(r.lat)
			c.Lon, c.Lat = &lon, &lat
		}
		return c
	}
	add := func(r outRow) {
		if r.posteID != nil {
			p := places[*r.posteID]
			r.kind, r.net, r.approx = p.kind, p.net, p.approx || !p.hasGeom
			// An approximate position is not worth an arrow to the OSM object.
			if !r.approx || r.okey == nil {
				r.plon, r.plat = &p.lon, &p.lat
			}
		}
		if r.okey != nil {
			o := osm[*r.okey]
			r.version, r.otags = o.version, o.tags
			if !o.noPos {
				r.olon, r.olat = &o.lon, &o.lat
			}
			if r.posteID == nil {
				r.kind = o.kind
			}
			if r.ptags != nil {
				st, diff := TagCheck(r.kind, r.net, r.ptags, o.tags)
				r.tagStatus, r.diff = &st, diff
				tagCounts[st]++
			}
		}
		counts[r.mtype]++
		kindCounts[r.kind]++
		if r.approx {
			nApprox++
		}
		if r.ambiguous {
			nAmbiguous++
		}
		ts, amb := "", 0
		if r.tagStatus != nil {
			ts = *r.tagStatus
		}
		if r.ambiguous {
			amb = 1
		}
		combos[fmt.Sprintf("%s|%s|%d|%s|%s", r.mtype, ts, amb, r.kind, r.net)]++
		out = append(out, r)
	}
	ptr := func(f float64) *float64 { return &f }

	for _, m := range matches {
		c := m.c
		p := places[c.ID]
		others := append([]*Cand(nil), m.others...)
		sort.SliceStable(others, func(i, j int) bool { return others[i].Score > others[j].Score })
		if len(others) > 5 {
			others = others[:5]
		}
		var cands []candJSON
		for _, o := range others {
			cands = append(cands, candOf(o, nil))
		}
		ref, key := c.ID, c.OSM
		lon, lat, dist := p.lon, p.lat, ptr(pyval.Round(c.Dist, 1))
		if (p.approx || !p.hasGeom) && !osm[key].noPos { // shown where OSM has it
			lon, lat, dist = osm[key].lon, osm[key].lat, nil
		}
		add(outRow{id: ref, mtype: m.mtype, lon: lon, lat: lat, posteID: &ref, ptags: p.tags, okey: &key,
			dist: dist, score: ptr(c.Score), cands: cands, ambiguous: len(m.others) > 0})
	}
	unplaced := map[string]int{}
	for _, ref := range order {
		if usedPlace[ref] {
			continue
		}
		p := places[ref]
		if !p.hasGeom {
			unplaced[p.kind]++ // nowhere to show it: listed by /v1/unplaced
			continue
		}
		// Nearest (unassigned or not) OSM objects as a hint for mappers.
		near := append([]*Cand(nil), byPlace[ref]...)
		sort.SliceStable(near, func(i, j int) bool { return near[i].Dist < near[j].Dist })
		if len(near) > 3 {
			near = near[:3]
		}
		var cands []candJSON
		for _, o := range near {
			taken := usedOSM[use{o.OSM, p.net}]
			cands = append(cands, candOf(o, &taken))
		}
		ref := ref
		add(outRow{id: ref, mtype: "poste_only", lon: p.lon, lat: p.lat, posteID: &ref, ptags: p.tags, cands: cands})
	}
	refOwner := map[string]OSMKey{}
	for _, m := range matches {
		if m.c.Ref {
			refOwner[codes[m.c.ID]] = m.c.OSM
		}
	}
	notes := map[string]int{}
	for _, k := range osmOrder {
		if usedAny[k] {
			continue
		}
		o := osm[k]
		net := Poste
		switch {
		case o.kind == Locker || o.kind == Ritiro:
			if str(o.tags["amenity"]) == "post_depot" {
				continue // mostly closed to the public
			}
			if net = Altri; len(o.nets) > 0 {
				net = o.nets[0]
			}
		case o.owner == OfOthers:
			continue
		}
		k := k
		// Why it has no match, when its code tells.
		var note map[string]any
		for _, id := range Codes(o.kind, o.tags) {
			code := id[strings.Index(id, ":")+1:]
			if other, ok := refOwner[id]; ok {
				note = map[string]any{"why": "duplicate", "ref": code, "osm_type": other.Type, "osm_id": other.ID}
				break
			}
			if !listed[id] && !strings.HasPrefix(id, "loc:") {
				note = map[string]any{"why": "unlisted", "ref": code}
			}
		}
		switch {
		case (o.kind == Locker || o.kind == Ritiro) && len(o.nets) == 0:
			note = map[string]any{"why": "no_network"} // OSM does not say whose it is
		case lists[o.kind+"|"+net] == 0:
			note = map[string]any{"why": "no_list"} // nothing to compare it with
		case net == Amazon && o.kind == Locker && (note == nil || note["why"] == "unlisted"):
			note = map[string]any{"why": "partial_list"} // All The Places finds about half of them
		}
		if note != nil {
			notes[note["why"].(string)]++
		}
		add(outRow{id: fmt.Sprintf("osm:%s%d", k.Type, k.ID), mtype: "osm_only", lon: o.lon, lat: o.lat, okey: &k, net: net, note: note})
	}

	stats := Stats{
		"generation": gen, "model": ModelVersion, "osm_timestamp": osmTS, "built_at": pyval.IsoNow(),
		"counts": counts, "tag_counts": tagCounts, "ambiguous": nAmbiguous,
		"kind_counts": kindCounts, "approx": nApprox, "unplaced": unplaced, "osm_only_notes": notes,
		"total": len(places), "lists": lists, "osm_total": len(osm), "combos": combos,
	}
	dirtyAt, _ := pyval.Float(dirty["at"])

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE result_in (
			id text, match_type text, tag_status text, ambiguous boolean, kind text, net text, approx boolean, note jsonb, lon float8, lat float8,
			poste_id text, plon float8, plat float8, poste_tags jsonb, osm_type text, osm_id bigint, osm_version integer,
			olon float8, olat float8, osm_tags jsonb, distance_m real, score real, diff jsonb, candidates jsonb
		) ON COMMIT DROP`); err != nil {
			return err
		}
		src := make([][]any, len(out))
		for i, r := range out {
			var ot *string
			var oid *int64
			if r.okey != nil {
				ot, oid = &r.okey.Type, &r.okey.ID
			}
			var dist, score *float32
			if r.dist != nil {
				d := float32(*r.dist)
				dist = &d
			}
			if r.score != nil {
				s := float32(*r.score)
				score = &s
			}
			src[i] = []any{r.id, r.mtype, r.tagStatus, r.ambiguous, r.kind, r.net, r.approx, jsonOrNil(r.note, r.note == nil), r.lon, r.lat, r.posteID, r.plon, r.plat,
				jsonOrNil(r.ptags, r.ptags == nil), ot, oid, r.version, r.olon, r.olat,
				jsonOrNil(r.otags, r.otags == nil), dist, score,
				jsonOrNil(r.diff, r.diff == nil), jsonOrNil(r.cands, r.cands == nil)}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"result_in"}, []string{"id", "match_type", "tag_status", "ambiguous", "kind", "net", "approx", "note",
			"lon", "lat", "poste_id", "plon", "plat", "poste_tags", "osm_type", "osm_id", "osm_version", "olon", "olat",
			"osm_tags", "distance_m", "score", "diff", "candidates"}, pgx.CopyFromRows(src)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM result"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO result (id, match_type, tag_status, ambiguous, kind, net, approx, note, geom, poste_id, poste_geom,
				poste_tags, osm_type, osm_id, osm_version, osm_geom, osm_tags, distance_m, score, diff, candidates, generation)
			SELECT id, match_type, tag_status, ambiguous, kind, net, approx, note, ST_SetSRID(ST_MakePoint(lon, lat), 4326), poste_id,
				CASE WHEN plon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(plon, plat), 4326) END, poste_tags,
				osm_type, osm_id, osm_version,
				CASE WHEN olon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(olon, olat), 4326) END, osm_tags,
				distance_m, score, diff, candidates, $1
			FROM result_in`, gen); err != nil {
			return err
		}
		stats["duration_s"] = pyval.Round(time.Since(t0).Seconds(), 1)
		if err := db.SetState(ctx, tx, "conflation", stats); err != nil {
			return err
		}
		// Only clear the flag if nothing changed since we read the inputs.
		_, err := tx.Exec(ctx, "DELETE FROM kv_state WHERE key = 'conflation.dirty' AND (value->>'at')::float8 <= $1", dirtyAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("conflation done", "generation", gen, "counts", counts, "seconds", stats["duration_s"])
	return stats, nil
}
