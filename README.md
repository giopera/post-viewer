# Poste (post-viewer)

Sister project of [CSCS](https://github.com/giopera/pun-viewer) (charging stations) and
[FSCS](https://github.com/giopera/fuel-viewer) (fuel), for post and parcels. It matches the post offices,
post boxes, parcel lockers and pickup points of Poste Italiane, InPost, Amazon, FedEx and Kipoint with
**OpenStreetMap**. It is not a site of Poste Italiane or of the couriers.

- **Web panel:** `web/` (static, GitHub Pages; at <https://poste.giope.re>)
- **API:** `backend/` (Go, Docker Compose; at <https://api-poste.giope.re>)

```
 osm-updater stack: OSM Italy + minutely diffs ──► PostGIS ──► view osm_feeds.post_italy
                                                                      │
 this stack:  map of poste.it ─────► places ──► comparison ◄──────────┘ ──► API ──► web
              All The Places ──────►   │              └──► .osm.pbf dumps
              InPost, FedEx ───────►   ▲
              shops of OSM (osm-updater /v1/nearby)
```

## Data sources

| Network | Offices, boxes | Lockers | Shops and branches where parcels are picked up |
| --- | --- | --- | --- |
| Poste Italiane | poste.it, All The Places | poste.it | poste.it (Punto Poste) |
| InPost | | own API (6,103) | own API (3,750) |
| Amazon | | All The Places (2,969, about half of them) | |
| FedEx | | | own locator (1,377) |
| Kipoint | | | All The Places (143) |
| BRT, GLS, DHL, UPS, others | | only from OSM | only from OSM |

Counts of 2026-12-27.

### Poste Italiane

**The API behind the map of poste.it** (`mapcollection.poste.it`). It has no way to ask for everything:

| Kind | Endpoint | How it is read |
| --- | --- | --- |
| Offices (`UfficioPostale`) | `v2/map/geoListByComune` | Pages of 50, about 250 requests |
| Boxes (`CassettaPostale`) | `v3/map/geoList` | By area: at most 20 for each request, so a full area is split in two |
| Lockers (`PuntoPosteLocker`), shops (`PuntoPosteLis`) | `v3/map/geoList` | As the boxes |

The areas start from the places already known, about 12 in each, so a reading of the boxes takes a few
thousand requests. They still cover the whole country, so new places are found. The worker makes one
request at a time, one every 1.5 s, and reads each kind once a week. Progress is in the database: a
restart goes on from where it was. A list much smaller than the previous one is refused.

**The reader is off by default** (`POSTE_CRAWL=false`). Poste's firewall refuses programs (HTTP 403, seen
on 2026-12-27 from a cloud machine and from a home connection). The program says who it is (`USER_AGENT`) and does not go around a refusal: it leaves that
reading, tries again after a day, and the site goes on with All The Places. `post worker probe` tells in
three requests whether your server is accepted, and prints a place of each kind as given and as read. The
lockers and the Punto Poste shops were written from the names used on Poste's page and **not yet tried on
a real answer**: look at that output first.

**[All The Places](https://www.alltheplaces.xyz/)** (spiders `poste_italiane_it` and
`poste_italiane_postboxes_it`) reads offices and boxes every week. It fills the site at the first start,
and again if poste.it stops answering for three weeks. When its run collected nothing (an empty file, as on
26 December 2026, when poste.it refused it) the site keeps the list it has; on a new server, load the file
of an earlier run with `post import`. It has no lockers of Poste: without a reading of
Poste's map, the lockers on OSM are shown but not compared.

### Couriers

- **InPost** has an open API with all its points (`api-it-points.easypack24.net`, 24 pages). Taken: those
  in service that hand over parcels.
- **FedEx** has a store locator that also answers in JSON (`local.fedex.com`). Taken: branches and the
  shops where parcels are picked up. Some 8,900 more shops only take parcels in, and are left out.
- **Amazon** and **Kipoint** come from All The Places (`amazon_locker_it`, `kipoint_it`). Amazon's own site
  does not admit programs (robots.txt). The spider finds about half of its lockers, going by those that
  OSM has with a label, so a locker missing from the list says nothing.

Read every week, one request each half second. Looked at on 2026-12-27 and **not** read:

| Courier | Why |
| --- | --- |
| BRT | robots.txt of mybrt.it excludes everything |
| DHL | robots.txt excludes the service of the map; the terms of the official API do not allow storing its places or building a database with them |
| GLS | the search is in a part excluded by robots.txt, one town at a time |
| UPS, Mail Boxes Etc. | access refused (HTTP 403) |

Their lockers and pickup points on OSM are shown as network `altri`, without a comparison.

### What to know about the data

- **No open licence was found for any of these lists, so nothing of it may be copied into OSM.** The page opens the editors on
  the right spot and at most prepares the tags that say what the object is (`amenity`, `operator`,
  `brand`,
  `post_office=post_partner`). Codes and times are on the box, on the locker and at the door: go and look.
- The opening hours are those of the next seven days. When there is a holiday among them (or 14 August,
  24 and 31 December, when offices close early), that weekday is taken from an earlier reading, or left
  out of the comparison.
- About 600 boxes share their position with boxes at other addresses: the page marks it as approximate.

## Comparison with OSM

The code of Poste is what mappers put in `ref`: the *frazionario* of an office (`42002`), the number on
the plate of a box (`L8580012`). Lockers have the code of InPost (`ITRMA17320`) or the word on the label
of Amazon (`rocco`), in `ref`, `branch` or the name; shops have `ref:inpost` and `ref:fedex`. Only objects
of the same kind are compared, and never those of another network.

A **pickup point** (`ritiro`) is on OSM a shop with `post_office=post_partner` and the networks in
[`post_office:brand`](https://wiki.openstreetmap.org/wiki/Key:post_office), or an `office=courier`. One
shop can work for several networks, and is matched with each of them. Most shops are on OSM without
these tags: the updater looks for them in its extract (`/v1/nearby`) around each pickup point, and the
best one by name, type of shop and address becomes a `host`.

| `match_type` | Meaning |
| --- | --- |
| `ref` | The OSM object has the code, within 5 km (`REF_RADIUS_M`; farther, the code is taken as a mistake). |
| `near` | An office or a pickup point within 75 m, a box or a locker within 50 m. |
| `probable` | A box, a locker or a pickup point within 150 m. An office within 250 m, or 500 m with a similar name or the same address. |
| `host` | The shop of a pickup point is on OSM within 150 m, without the service. Not counted as found. |
| `poste_only` | Not found on OSM. |
| `osm_only` | On OSM, without a place in the list of its network: closed, removed, or of a network without a list (`note` tells). |

Matching is one-to-one, best score first. `ambiguous` flags another candidate that was almost as good.

`tag_status` (matched places): `ok`, `missing` or `conflict`. Compared: `operator` and `ref`; `phone` and
`opening_hours` of the offices; `collection_times` of the boxes; `brand` and `opening_hours` of the
lockers (not when missing and the locker is always open); the `post_office:*` tags of the shops. Hours are compared day by day, and only plain weekly values. `diff` gives `[poste, osm, state]`
per differing key.

## API

Read-only JSON with ETag caching and gzip. `GET /docs` has the OpenAPI page.

| Endpoint | Description |
| --- | --- |
| `GET /v1/places?bbox=minLon,minLat,maxLon,maxLat` | Results as GeoJSON (grid clusters when more than `limit`). Filters: `types`, `tags`, `kinds` (`ufficio`, `cassetta`, `locker`, `ritiro`), `nets` (`poste`, `inpost`, `amazon`, `fedex`, `kipoint`, `altri`), `ambiguous`, `name`. |
| `GET /v1/places/{id}` | Full record (`uff:42002`, `cas:L8580012`, `inp:ITRMA17320`, `amz:`, `fdx:`, `kip:`, `loc:`, `lis:` or `osm:n123`). `poste` is the place in the list of its network. |
| `GET /v1/stats?by=match_type\|province` | Counts. |
| `GET /v1/status` | Lists read, reading in progress, OSM feed, last rebuild, errors and warnings. |
| `GET /v1/unplaced` | Places without a position and not found on OSM. |
| `GET /v1/dumps/latest.osm.pbf` | The latest comparison as an OSM PBF. |

## Running the API (Docker)

It needs a running [osm-updater](https://github.com/giopera/osm-updater) stack on the same host, and uses
its own schema (`post`), feed (`post_italy`) and port (8091).

```sh
# 1. In the osm-updater directory: a database login
docker compose exec updater osm-updater add-client post

# 2. Here
git clone https://github.com/giopera/post-viewer.git && cd post-viewer
cp .env.example .env        # set POST_DATABASE_URL (step 1) and UPDATER_TOKEN (the updater's CONTROL_TOKEN)
docker compose up -d
docker compose logs -f worker
```

Then point `api-poste.giope.re` at `127.0.0.1:8091`. The new feed makes the updater read its Italy extract
again: the other sites get no OSM changes until that ends (some minutes). Offices and boxes are there as
soon as the feed is ready, the couriers a minute later; the lockers and shops of Poste after the first
reading of its map, if it accepts your server:

```sh
docker compose exec worker post worker probe
```

To update: `git pull && docker compose pull && docker compose up -d`.

```sh
docker compose exec worker post worker couriers   # read InPost and FedEx, if older than a week
docker compose exec worker post worker hosts      # look for the shops of the pickup points
docker compose exec worker post worker conflate   # rebuild the comparison now
curl -s localhost:8091/v1/status | jq
```

## Web panel

A static page in Italian (MapLibre GL, no build step). Test it with
`python -m http.server -d web 5173` and `http://localhost:5173/?api=http://localhost:8091`.

`?r=<id>` in the address opens a place (`uff:42002`, `n123`), so an open place can be shared.

`web/ui.css` and `web/ui.js` are the same files in all the map sites; `data-site` on `<body>` selects
the site. After a change, copy both files to the other repositories.

## Development

```sh
cd backend
go vet ./... && go test ./...
go build -o post ./cmd/post
./post import ufficio poste_italiane_it.geojson    # load a file of All The Places
DATA_DIR=./data ./post serve                       # API on :8000
```

## Licences and attribution

- Code: MIT (see `LICENSE`).
- Offices, boxes, lockers and pickup points: Poste Italiane, InPost, Amazon, FedEx, Kipoint; no open licence. Matched and normalised here.
- OpenStreetMap data © OpenStreetMap contributors, [ODbL](https://www.openstreetmap.org/copyright). The comparison output contains OSM data.
- MapLibre GL JS 4.7.1: BSD-3-Clause, in `web/vendor/` with its licence.
- Basemap: MapTiler with a key, otherwise the OSM vector tiles and the CC0 "colorful" style in `web/basemap/`.
