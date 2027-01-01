package poste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/hours"
	"github.com/giopera/post-viewer/backend/internal/pyval"
)

const (
	fromPoste = "poste.it"
	fromATP   = "alltheplaces"
)

// Fallback imports from All The Places the lists it reads for us (Amazon and
// Kipoint) and those of Poste that were never read from Poste's map, or not for
// FallbackDays, when it has newer data.
func Fallback(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) error {
	var firstErr error
	for _, src := range Sources {
		if src.Spider == "" {
			continue
		}
		st, err := db.GetMap(ctx, pool, src.State())
		if err != nil {
			return err
		}
		have := when(st["collected_at"])
		if st["source"] == fromPoste && time.Since(have) < time.Duration(cfg.FallbackDays)*24*time.Hour {
			continue
		}
		places, at, err := fetchATP(ctx, cfg, src)
		switch {
		case errors.Is(err, errNoPlaces) && st["collected_at"] != nil:
			// Trying again is useless until the next weekly run.
			slog.Warn("All The Places has no data in this run; keeping old data", "list", src.Key, "collected_at", st["collected_at"])
			err = db.SetState(ctx, pool, src.State()+".warning", map[string]any{
				"list": src.Key, "message": "All The Places non ha nuovi dati (" + src.Key + "), tenuto l'elenco precedente", "at": pyval.IsoNow(),
			})
		case err == nil && at.After(have):
			err = Store(ctx, cfg, pool, src, places, fromATP, at, false)
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", src.Spider, err)
		}
	}
	return firstErr
}

func when(v any) time.Time {
	s, _ := v.(string)
	t, _ := pyval.ParseIso(s)
	return t
}

// Store replaces the places of a list. A list much smaller than the previous
// one is treated as an incomplete reading and kept out (unless force).
func Store(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, src Source, places []Place, source string, at time.Time, force bool) error {
	key := src.State()
	st, err := db.GetMap(ctx, pool, key)
	if err != nil {
		return err
	}
	old, _ := pyval.Float(st["count"])
	if len(places) == 0 && !force {
		return fmt.Errorf("%s: %s gave no places", src.Key, source)
	}
	if float64(len(places)) < old*cfg.PosteMinRatio && !force {
		slog.Warn("list looks incomplete; keeping old data", "list", src.Key, "count", len(places), "previous", old)
		return db.SetState(ctx, pool, key+".warning", map[string]any{
			"list": src.Key, "count": len(places), "previous": int(old),
			"message": "nuovo elenco incompleto (" + src.Key + "), tenuto il precedente", "at": pyval.IsoNow(),
		})
	}
	if src.Kind == conflate.Ufficio {
		if err := mergeHours(ctx, pool, places); err != nil {
			return err
		}
	}
	approx := MarkApprox(places)
	seen := map[string]bool{}
	rows := make([][]any, 0, len(places))
	noGeom := 0
	for _, p := range places {
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		b, err := json.Marshal(p.Tags)
		if err != nil {
			return err
		}
		var lon, lat *float64
		if p.HasGeom {
			lon, lat = &p.Lon, &p.Lat
		} else {
			noGeom++
		}
		rows = append(rows, []any{p.ID, p.Kind, lon, lat, p.Approx, string(b)})
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE point_in (id text PRIMARY KEY, kind text, lon float8, lat float8,
			approx boolean, tags jsonb) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"point_in"}, []string{"id", "kind", "lon", "lat", "approx", "tags"},
			pgx.CopyFromRows(rows)); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "DELETE FROM poste_point p WHERE kind = $1 AND net = $2 AND NOT EXISTS (SELECT 1 FROM point_in i WHERE i.id = p.id)", src.Kind, src.Net)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO poste_point (id, kind, net, geom, approx, tags, first_seen, last_seen)
			SELECT id, kind, $2, CASE WHEN lon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(lon, lat), 4326) END, approx, tags, $1, $1
			FROM point_in
			ON CONFLICT (id) DO UPDATE SET geom = EXCLUDED.geom, approx = EXCLUDED.approx, tags = EXCLUDED.tags,
				last_seen = EXCLUDED.last_seen, kind = EXCLUDED.kind`, at, src.Net); err != nil {
			return err
		}
		if err := db.SetState(ctx, tx, key, map[string]any{
			"source": source, "collected_at": pyval.Iso(at), "imported_at": pyval.IsoNow(), "count": len(rows),
			"removed": tag.RowsAffected(), "no_position": noGeom, "approx_position": approx,
		}); err != nil {
			return err
		}
		if err := db.DeleteState(ctx, tx, key+".warning"); err != nil {
			return err
		}
		return db.MarkDirty(ctx, tx, "poste")
	})
	if err != nil {
		return err
	}
	slog.Info("imported places", "list", src.Key, "source", source, "count", len(rows), "without_position", noGeom, "approximate_position", approx)
	return nil
}

// mergeHours takes the weekdays spoilt by a holiday from the hours stored before.
func mergeHours(ctx context.Context, pool *pgxpool.Pool, places []Place) error {
	rows, err := pool.Query(ctx, `SELECT id, tags->>'opening_hours', COALESCE(tags->>'@incerti', '') FROM poste_point
		WHERE kind = $1 AND tags ? 'opening_hours'`, conflate.Ufficio)
	if err != nil {
		return err
	}
	type prev struct {
		week      hours.Week
		uncertain string
	}
	old := map[string]prev{}
	var id, oh, unc string
	if _, err := pgx.ForEachRow(rows, []any{&id, &oh, &unc}, func() error {
		if w, ok := hours.Opening(oh); ok {
			old[id] = prev{w, unc}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, p := range places {
		u, _ := p.Tags["@incerti"].(string)
		o, ok := old[p.ID]
		if u == "" || !ok {
			continue
		}
		s, _ := p.Tags["opening_hours"].(string)
		if w, ok := hours.Opening(s); ok {
			w, u = hours.Merge(w, u, o.week, o.uncertain)
			setHours(p.Tags, w, u)
		}
	}
	return nil
}

// ImportATP stores a local file of All The Places.
func ImportATP(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, src Source, b []byte) error {
	places, at, err := ParseATP(b, src)
	if err != nil {
		return err
	}
	return Store(ctx, cfg, pool, src, places, fromATP, at, true)
}
