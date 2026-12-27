-- Post viewer schema. Idempotent: safe to run at every start. With the OSM updater's
-- database the tables go to the schema named like the login role (`post`).

-- Small key/value store for pipeline checkpoints. Updated in the same
-- transaction as the data it describes, so a crash never desynchronises them.
CREATE TABLE IF NOT EXISTS kv_state (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- One row per place of Poste Italiane. id = kind and Poste's own code
-- (uff:42002, cas:L8580012, loc:...). geom is NULL without valid coordinates;
-- approx marks a position shared by places with other addresses.
CREATE TABLE IF NOT EXISTS poste_point (
    id         text PRIMARY KEY,
    kind       text NOT NULL, -- ufficio, cassetta or locker
    geom       geometry(Point, 4326),
    approx     boolean NOT NULL DEFAULT false,
    tags       jsonb NOT NULL,
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS poste_point_kind_idx ON poste_point (kind);

-- A reading of Poste's map in progress: the areas (or pages) still to ask and
-- what was found so far. Kept here so that a restart goes on from there.
CREATE TABLE IF NOT EXISTS crawl_cell (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind     text NOT NULL,
    lat      float8 NOT NULL,
    lon      float8 NOT NULL,
    half_lat float8 NOT NULL,
    half_lon float8 NOT NULL,
    skip     integer NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS crawl_point (
    id   text PRIMARY KEY,
    kind text NOT NULL,
    data jsonb NOT NULL
);

-- OSM post offices, boxes and lockers: the view osm_station over the OSM updater's feed
-- (osm_feeds.<name>) is created by osmfeed.EnsureView once the feed exists.

-- Conflation output. Rebuilt atomically (DELETE + INSERT in one transaction),
-- so readers always see one complete generation.
CREATE TABLE IF NOT EXISTS result (
    id          text PRIMARY KEY,
    match_type  text NOT NULL,
    tag_status  text,
    ambiguous   boolean NOT NULL DEFAULT false,
    kind        text NOT NULL,                  -- ufficio, cassetta or locker
    approx      boolean NOT NULL DEFAULT false, -- Poste has no exact position
    note        jsonb,                          -- osm_only: why (code not in the list, code used twice)
    geom        geometry(Point, 4326) NOT NULL,
    poste_id    text,
    poste_geom  geometry(Point, 4326),
    poste_tags  jsonb,
    osm_type    char(1),
    osm_id      bigint,
    osm_version integer,
    osm_geom    geometry(Point, 4326),
    osm_tags    jsonb,
    distance_m  real,
    score       real,
    diff        jsonb,
    candidates  jsonb,
    generation  integer NOT NULL
);
CREATE INDEX IF NOT EXISTS result_geom_idx ON result USING gist (geom);
CREATE INDEX IF NOT EXISTS result_type_idx ON result (match_type);
CREATE INDEX IF NOT EXISTS result_tag_idx ON result (tag_status);
CREATE INDEX IF NOT EXISTS result_ref_idx ON result (poste_id);
