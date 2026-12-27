package poste

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/netx"
	"github.com/giopera/post-viewer/backend/internal/pyval"
)

// The API has no way to ask for everything at once:
//
//	v2/map/geoListByComune  offices, in pages of 50;
//	v3/map/geoList          any kind in a box, at most 20 with no sure order.
//
// So boxes and lockers are asked for by area. An area that answers with 20 may
// have more, and is split in two. The areas start from the places known from
// the previous reading, about cellTarget in each: thousands of requests fewer
// than starting from the whole country.
const (
	pageSize   = 50
	listLimit  = 20
	cellTarget = 12
	minHalf    = 0.0002 // about 20 m: a smaller area is read in pages
	maxAge     = 5 * 24 * time.Hour
	maxFails   = 12 // about seven hours, with the growing waits of Loop
)

// Cell is an area (centre and half sides in degrees) or, for the offices, a page.
type Cell struct {
	Lat, Lon, HalfLat, HalfLon float64
	Skip                       int
}

// Italy with San Marino and Vatican City.
var Italy = Cell{Lat: 41.25, Lon: 12.6, HalfLat: 5.85, HalfLon: 6.0}

// Split halves an area across its longer side (on the ground).
func (c Cell) Split() [2]Cell {
	a, b := c, c
	if c.HalfLon*math.Cos(c.Lat*math.Pi/180) > c.HalfLat {
		a.HalfLon, b.HalfLon = c.HalfLon/2, c.HalfLon/2
		a.Lon, b.Lon = c.Lon-c.HalfLon/2, c.Lon+c.HalfLon/2
	} else {
		a.HalfLat, b.HalfLat = c.HalfLat/2, c.HalfLat/2
		a.Lat, b.Lat = c.Lat-c.HalfLat/2, c.Lat+c.HalfLat/2
	}
	return [2]Cell{a, b}
}

// Plan divides an area into cells with at most target known points ([lon, lat]).
// Together the cells cover the whole area, so new places are found too.
func Plan(area Cell, pts [][2]float64, target int) []Cell {
	if len(pts) <= target {
		return []Cell{area}
	}
	axis, mid, half := 1, area.Lat, area.HalfLat
	if area.HalfLon*math.Cos(area.Lat*math.Pi/180) > area.HalfLat {
		axis, mid, half = 0, area.Lon, area.HalfLon
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i][axis] < pts[j][axis] })
	// Cut in the middle of the gap nearest to the median.
	cut := -1
	for d := 0; d < len(pts)/2 && cut < 0; d++ {
		for _, i := range []int{len(pts)/2 - d, len(pts)/2 + d} {
			if i > 0 && i < len(pts) && pts[i][axis]-pts[i-1][axis] > 1e-5 {
				cut = i
				break
			}
		}
	}
	if cut < 0 {
		return []Cell{area} // all in one spot
	}
	at := (pts[cut-1][axis] + pts[cut][axis]) / 2
	lo, hi := mid-half, mid+half
	a, b := area, area
	if axis == 0 {
		a.Lon, a.HalfLon = (lo+at)/2, (at-lo)/2
		b.Lon, b.HalfLon = (at+hi)/2, (hi-at)/2
	} else {
		a.Lat, a.HalfLat = (lo+at)/2, (at-lo)/2
		b.Lat, b.HalfLat = (at+hi)/2, (hi-at)/2
	}
	return append(Plan(a, pts[:cut], target), Plan(b, pts[cut:], target)...)
}

// next says what is still to ask after a cell answered with n places.
func next(src Source, c Cell, n int) []Cell {
	switch {
	case src.Kind == conflate.Ufficio:
		if n < pageSize {
			return nil
		}
		c.Skip += pageSize
		return []Cell{c}
	case n < listLimit:
		return nil
	case c.Skip > 0 || c.HalfLat <= minHalf && c.HalfLon <= minHalf:
		c.Skip += listLimit
		return []Cell{c}
	}
	h := c.Split()
	return h[:]
}

// ask makes one request to the API.
func ask(ctx context.Context, cfg *config.Config, c *http.Client, src Source, cell Cell) ([]json.RawMessage, error) {
	body := map[string]any{"tipoPunto": []string{src.Type}, "offset": cell.Skip}
	u := cfg.PosteAPI
	if src.Kind == conflate.Ufficio {
		u += "/v2/map/geoListByComune"
		body["limit"] = pageSize
	} else {
		u += "/v3/map/geoList"
		body["limit"] = listLimit
		body["lat"], body["lon"], body["spanLat"], body["spanLon"] = cell.Lat, cell.Lon, cell.HalfLat, cell.HalfLon
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if err := netx.Check(resp); err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var out struct {
		Data *struct {
			Punti []json.RawMessage `json:"listaPunti"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	if out.Data == nil {
		return nil, fmt.Errorf("%s: answer without data: %.200s", u, b)
	}
	return out.Data.Punti, nil
}

// Crawler reads Poste's map, one request at a time.
type Crawler struct {
	cfg  *config.Config
	pool *pgxpool.Pool
	http *http.Client
}

// NewCrawler makes a crawler.
func NewCrawler(cfg *config.Config, pool *pgxpool.Pool) *Crawler {
	return &Crawler{cfg: cfg, pool: pool, http: netx.Client(cfg.UserAgent, 45*time.Second)}
}

// Loop reads each kind every CrawlDays until ctx is cancelled. Progress is in
// the database, so it can stop at any moment and go on later.
func (c *Crawler) Loop(ctx context.Context) {
	wait := time.Duration(0)
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		busy, err := c.Step(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			fails++
			wait = min(time.Minute<<min(fails-1, 6), time.Hour)
			slog.Warn("reading Poste's map failed", "err", err, "retry_in", wait)
			if fails >= maxFails {
				if err := c.giveUp(ctx, err); err != nil {
					slog.Warn("giving up the reading failed", "err", err)
				} else {
					fails = 0
				}
			}
			// The site keeps the previous data: worth a note only when it lasts.
			if fails >= 5 {
				_ = db.SetState(ctx, c.pool, "crawl.warning", map[string]any{
					"message": "la mappa di Poste non risponde", "error": err.Error(), "at": pyval.IsoNow()})
			}
		default:
			if fails >= 5 {
				_ = db.DeleteState(ctx, c.pool, "crawl.warning")
			}
			fails = 0
			wait = time.Minute
			if busy {
				wait = time.Duration(c.cfg.CrawlDelayMS) * time.Millisecond
			}
		}
	}
}

// Step makes one request, or starts or ends a reading. busy is false when
// nothing is due.
func (c *Crawler) Step(ctx context.Context) (busy bool, err error) {
	st, err := db.GetMap(ctx, c.pool, "crawl")
	if err != nil {
		return false, err
	}
	if kind, _ := st["kind"].(string); kind != "" {
		for _, src := range posteSources() {
			if src.Key == kind {
				if time.Since(when(st["started_at"])) > maxAge {
					slog.Warn("reading too old, starting again", "kind", kind)
					return true, c.start(ctx, src)
				}
				return true, c.read(ctx, src, st)
			}
		}
	}
	for _, src := range posteSources() {
		last, err := db.GetMap(ctx, c.pool, src.State())
		if err != nil {
			return false, err
		}
		tried, err := db.GetMap(ctx, c.pool, "crawled."+src.Key)
		if err != nil {
			return false, err
		}
		due := time.Duration(c.cfg.CrawlDays) * 24 * time.Hour
		if last["source"] == fromPoste && time.Since(when(last["collected_at"])) < due || time.Since(when(tried["at"])) < 24*time.Hour {
			continue
		}
		return true, c.start(ctx, src)
	}
	return false, nil
}

func addCells(ctx context.Context, tx pgx.Tx, kind string, cells []Cell) error {
	rows := make([][]any, len(cells))
	for i, x := range cells {
		rows[i] = []any{kind, x.Lat, x.Lon, x.HalfLat, x.HalfLon, x.Skip}
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"crawl_cell"}, []string{"kind", "lat", "lon", "half_lat", "half_lon", "skip"}, pgx.CopyFromRows(rows))
	return err
}

func (c *Crawler) start(ctx context.Context, src Source) error {
	cells := []Cell{{}} // offices: the first page
	if src.Kind != conflate.Ufficio {
		rows, err := c.pool.Query(ctx, "SELECT ST_X(geom), ST_Y(geom) FROM poste_point WHERE kind = $1 AND net = $2 AND geom IS NOT NULL", src.Kind, src.Net)
		if err != nil {
			return err
		}
		var pts [][2]float64
		var x, y float64
		if _, err := pgx.ForEachRow(rows, []any{&x, &y}, func() error { pts = append(pts, [2]float64{x, y}); return nil }); err != nil {
			return err
		}
		cells = Plan(Italy, pts, cellTarget)
	}
	slog.Info("reading Poste's map", "kind", src.Key, "requests_at_least", len(cells))
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM crawl_cell"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM crawl_point"); err != nil {
			return err
		}
		if err := addCells(ctx, tx, src.Key, cells); err != nil {
			return err
		}
		return db.SetState(ctx, tx, "crawl", map[string]any{"kind": src.Key, "started_at": pyval.IsoNow(), "requests": 0})
	})
}

func (c *Crawler) read(ctx context.Context, src Source, st map[string]any) error {
	var id int64
	var cell Cell
	err := c.pool.QueryRow(ctx, "SELECT id, lat, lon, half_lat, half_lon, skip FROM crawl_cell ORDER BY id LIMIT 1").
		Scan(&id, &cell.Lat, &cell.Lon, &cell.HalfLat, &cell.HalfLon, &cell.Skip)
	if err == pgx.ErrNoRows {
		return c.finish(ctx, src, st)
	}
	if err != nil {
		return err
	}
	raw, err := ask(ctx, c.cfg, c.http, src, cell)
	if refused(err) {
		return c.giveUp(ctx, err)
	}
	if err != nil {
		return err
	}
	day := when(st["started_at"])
	batch := &pgx.Batch{}
	for _, r := range raw {
		p, err := ParsePoint(r, src, day)
		if err != nil {
			slog.Warn("place skipped", "err", err)
			continue
		}
		batch.Queue("INSERT INTO crawl_point (id, kind, data) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data", p.ID, src.Key, string(r))
	}
	n, _ := pyval.Float(st["requests"])
	st["requests"] = int(n) + 1
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM crawl_cell WHERE id = $1", id); err != nil {
			return err
		}
		if err := addCells(ctx, tx, src.Key, next(src, cell, len(raw))); err != nil {
			return err
		}
		return db.SetState(ctx, tx, "crawl", st)
	})
}

// refused tells an answer that means no from a passing fault.
func refused(err error) bool {
	var st *netx.StatusError
	return errors.As(err, &st) && st.Status >= 400 && st.Status < 500 &&
		st.Status != http.StatusRequestTimeout && st.Status != http.StatusTooManyRequests
}

// giveUp ends the reading in progress, so that the other kinds get their turn.
// This one is tried again after a day; the site keeps the data it has.
func (c *Crawler) giveUp(ctx context.Context, cause error) error {
	st, err := db.GetMap(ctx, c.pool, "crawl")
	if err != nil {
		return err
	}
	kind, _ := st["kind"].(string)
	if kind == "" {
		return nil
	}
	msg := "la mappa di Poste non risponde (" + kind + ")"
	if refused(cause) {
		msg = "la mappa di Poste rifiuta le richieste (" + kind + ")"
	}
	slog.Warn("reading given up, next try in a day", "kind", kind, "err", cause)
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		if err := db.SetState(ctx, tx, "list."+kind+".warning", map[string]any{"message": msg, "error": cause.Error(), "at": pyval.IsoNow()}); err != nil {
			return err
		}
		for _, q := range []string{"DELETE FROM crawl_cell", "DELETE FROM crawl_point"} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		if err := db.SetState(ctx, tx, "crawled."+kind, map[string]any{"at": pyval.IsoNow(), "requests": st["requests"], "error": cause.Error()}); err != nil {
			return err
		}
		return db.DeleteState(ctx, tx, "crawl")
	})
}

// Probe asks for a few places of each kind and prints one as the API gives it
// and as this program reads it. It does not touch the database.
func Probe(ctx context.Context, cfg *config.Config, w io.Writer) error {
	client := netx.Client(cfg.UserAgent, 45*time.Second)
	rome := Cell{Lat: 41.9, Lon: 12.49, HalfLat: 0.02, HalfLon: 0.02}
	var errs []error
	for i, src := range posteSources() {
		if i > 0 {
			time.Sleep(time.Duration(cfg.CrawlDelayMS) * time.Millisecond)
		}
		cell := rome
		if src.Kind == conflate.Ufficio {
			cell = Cell{}
		}
		raw, err := ask(ctx, cfg, client, src, cell)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Key, err))
			continue
		}
		fmt.Fprintf(w, "%s: %d places\n", src.Key, len(raw))
		if len(raw) == 0 {
			continue
		}
		fmt.Fprintf(w, "  given: %s\n", raw[0])
		p, err := ParsePoint(raw[0], src, time.Now())
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Key, err))
			continue
		}
		b, _ := json.Marshal(p)
		fmt.Fprintf(w, "  read:  %s\n", b)
	}
	return errors.Join(errs...)
}

func (c *Crawler) finish(ctx context.Context, src Source, st map[string]any) error {
	at := when(st["started_at"])
	rows, err := c.pool.Query(ctx, "SELECT data FROM crawl_point WHERE kind = $1 ORDER BY id", src.Key)
	if err != nil {
		return err
	}
	var places []Place
	var raw []byte
	if _, err := pgx.ForEachRow(rows, []any{&raw}, func() error {
		p, err := ParsePoint(raw, src, at)
		if err == nil {
			places = append(places, p)
		}
		return nil
	}); err != nil {
		return err
	}
	storeErr := Store(ctx, c.cfg, c.pool, src, places, fromPoste, at, false)
	slog.Info("reading ended", "kind", src.Key, "requests", st["requests"], "places", len(places), "err", storeErr)
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		if storeErr != nil {
			if err := db.SetState(ctx, tx, src.State()+".warning", map[string]any{
				"message": "lettura della mappa di Poste non riuscita (" + src.Key + ")", "error": storeErr.Error(), "at": pyval.IsoNow()}); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM crawl_point"); err != nil {
			return err
		}
		if err := db.SetState(ctx, tx, "crawled."+src.Key, map[string]any{"at": pyval.IsoNow(), "requests": st["requests"], "places": len(places)}); err != nil {
			return err
		}
		return db.DeleteState(ctx, tx, "crawl")
	})
}
