/* Uffici postali, cassette e locker di Poste Italiane confrontati con OpenStreetMap.
   Plain JS + MapLibre, nessun passaggio di build. */
(function () {
  "use strict";

  const { esc, HOVER, wikiKey, flash } = UI; // interfaccia comune (ui.js)

  const cfg = window.POST_VIEWER_CONFIG;
  const params = new URLSearchParams(location.search);
  const API = (params.get("api") || cfg.apiUrl).replace(/\/$/, "");

  // Ogni punto ha più categorie indipendenti:
  //  - tipo: ufficio, cassetta o locker (forma del simbolo: cerchio, quadrato, rombo);
  //  - abbinamento: come è stata trovata la corrispondenza su OSM (colore del punto);
  //  - tag: se i tag OSM sono coerenti con i dati di Poste (anello attorno al punto);
  //  - candidati: se c'erano altri oggetti OSM altrettanto plausibili (alone viola).
  // [chiave, colore, etichetta, descrizione]
  const KIND = [
    ["ufficio", "#475569", "Uffici Postali", "amenity=post_office"],
    ["cassetta", "#475569", "Cassette Postali", "amenity=post_box"],
    ["locker", "#475569", "Locker", "Ritiro e spedizione dei pacchi: amenity=parcel_locker. Su OSM, solo quelli di Poste (PuntoPoste, Locker Italia)"],
  ];
  const KIND_NAME = { ufficio: "Ufficio postale", cassetta: "Cassetta postale", locker: "Locker" };
  const KIND_MANY = { ufficio: ["ufficio", "uffici"], cassetta: ["cassetta", "cassette"], locker: ["locker", "locker"] };
  const count = (k, n) => `${UI.num(n)} ${KIND_MANY[k][n === 1 ? 0 : 1]}`;
  const MATCH = [
    ["ref", "#065f46", "Trovato Per Codice", "OSM riporta il codice di Poste (ref) entro 5 km"],
    ["near", "#16a34a", "Trovato Vicino", "Dello stesso tipo su OSM: uffici entro 75 m, cassette e locker entro 50 m"],
    ["probable", "#0891b2", "Trovato Probabile", "Uffici entro 250 m, o 500 m con nome simile o stesso indirizzo; cassette e locker entro 150 m"],
    ["poste_only", "#dc2626", "Solo Poste", "Non trovato su OpenStreetMap"],
    ["osm_only", "#64748b", "Solo OSM", "Su OpenStreetMap, senza un punto di Poste abbinato: può essere chiuso, rimosso o di un altro operatore"],
  ];
  const TAGS = [
    ["ok", "#4ade80", "Tag Coerenti", "Nessuna differenza, o solo valori equivalenti"],
    ["missing", "#f59e0b", "Tag Mancanti Su OSM", "OSM non ha tutti i tag che si possono confrontare: operatore, codice, telefono, orari"],
    ["conflict", "#e11d48", "Tag In Conflitto", "Valori diversi: orari, telefono, codice o operatore"],
    ["none", "#cbd5e1", "Senza Confronto", "Solo Poste o solo OSM: niente da confrontare"],
  ];
  const AMB_COLOR = "#7c3aed";
  const AMB_DESC = "Altri oggetti OSM vicini sono candidati altrettanto plausibili";
  const COLOR = Object.fromEntries(MATCH.map(([t, c]) => [t, c]));
  const NAME = Object.fromEntries([...MATCH, ...TAGS].map(([t, , n]) => [t, n]));
  const DESC = Object.fromEntries([...MATCH, ...TAGS].map(([t, , , d]) => [t, d]));
  const TAG_COLOR = Object.fromEntries(TAGS.map(([t, c]) => [t, c]));
  // Segno bianco di ogni abbinamento, disegnato da ui.js nei punti, nella legenda e
  // nell'elenco: le categorie si distinguono anche senza vedere i colori.
  const MARK = { ref: "code", near: "near", probable: "probable", poste_only: "missing", osm_only: "osm" };
  const OSM_TYPE = { n: "node", w: "way", r: "relation" };
  const PCT = new Intl.NumberFormat("it-IT", { style: "percent", maximumFractionDigits: 1 });
  const PCT0 = new Intl.NumberFormat("it-IT", { style: "percent", maximumFractionDigits: 0 });
  const DATE_FMT = new Intl.DateTimeFormat("it-IT", { dateStyle: "medium", timeStyle: "short", timeZone: "Europe/Rome" });
  const DAY_FMT = new Intl.DateTimeFormat("it-IT", { day: "numeric", month: "long", year: "numeric", timeZone: "Europe/Rome" });

  // Filtri: chiavi "k:<tipo>", "m:<abbinamento>", "t:<tag>". Un punto è visibile se tutte
  // le sue categorie sono attive. "a:0" manca quando si mostrano solo gli ambigui.
  const ALL_KEYS = [...KIND.map(([t]) => "k:" + t), ...MATCH.map(([t]) => "m:" + t), ...TAGS.map(([t]) => "t:" + t), "a:0"];
  const saved = JSON.parse(localStorage.getItem("pv-filters") || "null");
  const enabled = new Set((saved || ALL_KEYS).filter((k) => ALL_KEYS.includes(k)));
  const passes = (k, m, t, a) => enabled.has("k:" + k) && enabled.has("m:" + m) && enabled.has("t:" + (t || "none")) && (a || enabled.has("a:0"));
  const parseCombo = (key) => { const [m, t, a, k] = key.split("|"); return [k, m, t || null, a === "1"]; };

  // ---------------------------------------------------------------- legenda
  // Clic sul nome: mostra/nasconde la categoria (simbolo sbiadito se nascosta).
  // Al passaggio del mouse: descrizione e totale in Italia.
  const legendEl = document.getElementById("legend-compare");
  const legendItems = {};
  function toggle(key, on) {
    on ? enabled.add(key) : enabled.delete(key);
    localStorage.setItem("pv-filters", JSON.stringify([...enabled]));
    showCounts();
    render(); // i filtri lavorano sui dati già scaricati: nessuna nuova richiesta
  }
  const ACTION = ["m:poste_only", "t:missing", "t:conflict"]; // voci su cui c'è da lavorare
  function legendGroup(title, options, prefix, items, swatch) {
    const box = UI.legendGroup(title, { parent: legendEl, ...options });
    for (const [t, color, name, desc] of items) {
      const key = prefix + t;
      const btn = document.createElement("button");
      btn.className = ACTION.includes(key) ? "lg-item act" : "lg-item";
      btn.type = "button";
      btn.setAttribute("aria-pressed", String(enabled.has(key)));
      btn.innerHTML = `${swatch(t, color)}<span class="name">${name}</span><span class="lg-n"></span><span class="tip">${desc}</span>`;
      btn.addEventListener("click", () => {
        toggle(key, !enabled.has(key));
        btn.setAttribute("aria-pressed", String(enabled.has(key)));
      });
      legendItems[key] = btn;
      box.append(btn);
    }
  }
  // I totali in Italia sono accanto a ogni voce.
  const filtersActive = () => !ALL_KEYS.every((k) => enabled.has(k));
  function showAll() {
    ALL_KEYS.forEach((k) => enabled.add(k));
    Object.values(legendItems).forEach((b) => b.setAttribute("aria-pressed", "true"));
    showSwitch();
    localStorage.removeItem("pv-filters");
    updateFilteredBadge();
    showCounts();
    render();
  }
  const updateFilteredBadge = () => UI.setFiltered(filtersActive(), showAll);
  legendEl.addEventListener("click", () => setTimeout(updateFilteredBadge));

  // Quasi tutti hanno un solo candidato: un interruttore al posto di due voci.
  const ambRow = document.createElement("button");
  ambRow.type = "button";
  ambRow.className = "lg-item lg-switch";
  ambRow.setAttribute("role", "switch");
  ambRow.innerHTML = `<span class="swatch halo"></span><span class="name">Solo Ambigui</span><span class="lg-n"></span><span class="tip">${AMB_DESC}. Negli aggregati: anello interno</span>`;
  const showSwitch = () => ambRow.setAttribute("aria-checked", String(!enabled.has("a:0")));
  showSwitch();
  ambRow.addEventListener("click", () => { toggle("a:0", !enabled.has("a:0")); showSwitch(); });
  updateFilteredBadge();

  // Il tipo viene prima: i numeri degli altri gruppi sono dei soli tipi scelti.
  legendGroup("Tipo", { scope: "in Italia" }, "k:", KIND, (t, c) => `<span class="swatch ${t}" style="background:${c}"></span>`);
  legendGroup("Abbinamento", { ring: "anello esterno" }, "m:", MATCH, (t, c) => UI.swatch(c, MARK[t]));
  // Chiuso alla prima visita: così le altre voci stanno tutte in una finestra alta 800 px.
  legendGroup("Tag", { ring: "anello medio", open: false }, "t:", TAGS, (t, c) => UI.ring(c, t));
  legendEl.append(ambRow);

  document.getElementById("dump").href = `${API}/v1/dumps/latest.osm.pbf`;

  // ---------------------------------------------------------------- mappa
  const map = UI.createMap(cfg);

  const empty = { type: "FeatureCollection", features: [] };
  // I collegamenti lunghi attraversano la città con gli estremi fuori vista: si vedono solo
  // per il punto aperto nei dettagli.
  const FAR_M = 250;
  let selected = "";
  const linkFilter = () => ["any", ["!", ["get", "far"]], ["==", ["get", "id"], selected]];
  function select(id) {
    selected = id;
    for (const l of ["links", "arrows"]) if (map.getLayer(l)) map.setFilter(l, linkFilter());
  }
  const colorExpr = ["match", ["get", "match_type"], ...MATCH.flatMap(([t, c]) => [t, c]), "#000"];
  const linkColor = ["case", ["get", "alt"], AMB_COLOR, colorExpr];

  // Punta di freccia: triangolo pieno, disegnato in alta risoluzione per ogni colore
  // (niente SDF, così i bordi restano nitidi). Misure in px CSS a icon-size 1 (zoom 20).
  const ARROW = { len: 14, wide: 11, ratio: 4 };
  const ARROW_MIN_PX = 32; // sotto questa lunghezza della linea la punta si nasconde
  function arrowImage(color) {
    const r = ARROW.ratio, w = ARROW.len * r, h = ARROW.wide * r, c = document.createElement("canvas");
    c.width = w; c.height = h;
    const g = c.getContext("2d");
    g.fillStyle = color;
    g.beginPath();
    g.moveTo(w, h / 2);
    g.lineTo(0, 0);
    g.lineTo(0, h);
    g.closePath();
    g.fill();
    return g.getImageData(0, 0, w, h);
  }

  // Simbolo delle cassette (quadrato) e dei locker (rombo, lo stesso ruotato dalla mappa),
  // con il bordo del colore dello stato dei tag.
  function squareImage(match, tag) {
    const r = ARROW.ratio, n = 20 * r, compared = tag !== "none", w = (compared ? 3 : 1.5) * 1.35 * r, c = document.createElement("canvas");
    c.width = c.height = n;
    const g = c.getContext("2d");
    g.fillStyle = compared ? TAG_COLOR[tag] : "#fff";
    g.beginPath(); g.roundRect(0, 0, n, n, 4.5 * r); g.fill();
    // Come negli anelli degli uffici: tratteggiato in conflitto, due interruzioni se manca qualcosa.
    g.fillStyle = "#fff";
    const gaps = { conflict: [3.5, 10, 16.5], missing: [10] }[tag] || [], len = tag === "missing" ? 5 : 2.6;
    for (const at of gaps) {
      g.fillRect((at - len / 2) * r, 0, len * r, n);
      if (tag === "conflict") g.fillRect(0, (at - len / 2) * r, n, len * r);
    }
    g.fillStyle = COLOR[match];
    g.beginPath(); g.roundRect(w, w, n - 2 * w, n - 2 * w, 2.5 * r); g.fill();
    return g.getImageData(0, 0, n, n);
  }

  const CLICKABLE = ["stations", "boxes", "osmpos"];
  // Disegnate quando servono, anche dopo un cambio della mappa di base.
  const IMAGES = {
    ...Object.fromEntries([...MATCH, ["alt", AMB_COLOR]].map(([t, color]) => ["arrow-" + t, () => arrowImage(color)])),
    ...Object.fromEntries(MATCH.flatMap(([m]) => TAGS.map(([t]) => [`box-${m}-${t}`, () => squareImage(m, t)]))),
  };
  map.on("styleimagemissing", ({ id }) => {
    if (IMAGES[id] && !map.hasImage(id)) map.addImage(id, IMAGES[id](), { pixelRatio: ARROW.ratio });
  });

  // Appena c'è lo stile, senza aspettare le tile della mappa di base.
  map.once("style.load", () => {
    for (const id of ["stations", "links", "arrows", "osmpos"]) map.addSource(id, { type: "geojson", data: empty });

    // Linea continua Poste → OSM con la punta di freccia sull'oggetto OSM.
    map.addLayer({ id: "links", type: "line", source: "links", filter: linkFilter(),
      layout: { "line-cap": "round" },
      paint: { "line-color": linkColor, "line-width": ["interpolate", ["linear"], ["zoom"], 12, 1.5, 16, 2.5, 20, 3.5] } });
    // Tutto è calcolato dal motore della mappa a ogni fotogramma, così punta, linea e
    // nodo restano allineati anche durante lo zoom. La punta tocca il bordo del nodo OSM
    // e si nasconde quando la linea è troppo corta per contenerla.
    const zooms = [13, 14, 15, 16, 17, 18, 19, 20, 21, 22];
    map.addLayer({ id: "arrows", type: "symbol", source: "arrows", minzoom: 13, filter: linkFilter(),
      layout: { "icon-image": ["case", ["get", "alt"], "arrow-alt", ["concat", "arrow-", ["get", "match_type"]]],
                "icon-anchor": "right", "icon-rotate": ["get", "rot"],
                "icon-rotation-alignment": "map", "icon-pitch-alignment": "map",
                "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 13, 0.6, 16, 0.8, 20, 1],
                // distanza punta-centro = raggio + bordo del nodo OSM, in unità dell'icona
                "icon-offset": ["interpolate", ["linear"], ["zoom"], 13, ["literal", [-12, 0]], 16, ["literal", [-10.6, 0]], 20, ["literal", [-8.5, 0]]] },
      paint: { "icon-opacity": ["step", ["zoom"], 0,
        ...zooms.flatMap((z) => [z, ["case", [">=", ["get", "l0"], ARROW_MIN_PX / 2 ** z], 1, 0]])] } });
    // Nodo OSM di arrivo: cerchio bianco bordato del colore dell'abbinamento.
    map.addLayer({ id: "osmpos", type: "circle", source: "osmpos",
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 10, 3.5, 16, 6],
               "circle-color": "#fff", "circle-stroke-width": 2.5, "circle-stroke-color": linkColor } });
    // Alone viola per i punti ambigui.
    map.addLayer({ id: "halo", type: "circle", source: "stations", filter: ["==", ["get", "ambiguous"], true],
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 8, 9, 13, 12, 17, 16],
               "circle-color": "rgba(124,58,237,0.12)", "circle-stroke-width": 2, "circle-stroke-color": AMB_COLOR } });
    // Ufficio: cerchio; cassetta: quadrato; locker: rombo. Colore = abbinamento, anello = stato dei tag.
    // Le posizioni approssimative (centro del paese) sono semitrasparenti.
    map.addLayer({ id: "stations", type: "circle", source: "stations", filter: ["==", ["get", "kind"], "ufficio"],
      paint: {
        "circle-radius": ["interpolate", ["linear"], ["zoom"], 8, 5, 13, 7, 17, 10],
        "circle-color": colorExpr,
        "circle-opacity": ["case", ["get", "vague"], 0.45, 1],
        "circle-stroke-width": ["match", ["get", "tag_status"], ["ok", "missing", "conflict"], 3, 1.5],
        "circle-stroke-color": ["match", ["get", "tag_status"], "ok", TAG_COLOR.ok, "missing", TAG_COLOR.missing, "conflict", TAG_COLOR.conflict, "#fff"],
      } });
    const office = ["==", ["get", "kind"], "ufficio"];
    // Segni bianchi (ui.js): interruzioni dell'anello dei tag e categoria dell'abbinamento.
    const over = (id, filter, image, sizes, paint = {}) => map.addLayer({ id, type: "symbol", source: "stations", filter,
      layout: { "icon-image": image, "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 8, sizes[0], 13, sizes[1], 17, sizes[2]] }, paint });
    const mark = ["match", ["get", "match_type"], ...MATCH.flatMap(([t]) => [t, "mark-" + MARK[t]]), ""];
    const faded = { "icon-opacity": ["case", ["get", "vague"], 0.7, 1] };
    over("rings", ["all", office, ["in", ["get", "tag_status"], ["literal", ["missing", "conflict"]]]],
      ["concat", "ring-", ["get", "tag_status"]], [0.5, 0.7, 1]);
    over("marks", office, mark, [0.5, 0.7, 1], faded);
    map.addLayer({ id: "boxes", type: "symbol", source: "stations", filter: ["!=", ["get", "kind"], "ufficio"],
      layout: { "icon-image": ["concat", "box-", ["get", "match_type"], "-", ["coalesce", ["get", "tag_status"], "none"]],
                "icon-rotate": ["case", ["==", ["get", "kind"], "locker"], 45, 0],
                "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 8, 0.55, 13, 0.75, 17, 1.05] },
      paint: { "icon-opacity": ["case", ["get", "vague"], 0.5, 1] } });
    over("box-marks", ["!=", ["get", "kind"], "ufficio"], mark, [0.36, 0.5, 0.7], faded);

    for (const layer of CLICKABLE) {
      map.on("mouseenter", layer, () => (map.getCanvas().style.cursor = "pointer"));
      map.on("mouseleave", layer, () => (map.getCanvas().style.cursor = ""));
    }
    // Il nodo OSM apre lo stesso popup del punto collegato.
    map.on("click", (e) => {
      const f = map.queryRenderedFeatures(e.point, { layers: CLICKABLE })[0];
      if (f) openPopup(f.properties.id, UI.pointOf(f));
    });
    render();
  });

  // ---------------------------------------------------------------- dati per tile
  // La vista è divisa in tile (schema web mercator). Ogni tile viene scaricata
  // una sola volta e tenuta in cache: spostando la mappa si scaricano solo le
  // aree mancanti. Se una tile a zoom più basso contiene già tutti i punti
  // (non aggregati), viene riusata per gli zoom più alti senza nuove richieste.
  const MIN_TZ = 3, MAX_TZ = 14;
  const POINTS_FROM_TZ = 12; // sotto questo zoom si mostrano sempre aggregati
  const TILE_LIMIT = 1500;   // anche da vicino, oltre questa soglia l'API aggrega
  const GRID = 4;            // celle di aggregazione per lato di tile
  const CACHE_MAX = 600;
  const cache = new Map();  // "z/x/y" -> {clustered, features}
  const pending = new Set();
  let generation = null;

  const lon2x = (lon, z) => Math.floor(((lon + 180) / 360) * 2 ** z);
  const lat2y = (lat, z) => {
    const r = (Math.max(-85, Math.min(85, lat)) * Math.PI) / 180;
    return Math.floor(((1 - Math.log(Math.tan(r) + 1 / Math.cos(r)) / Math.PI) / 2) * 2 ** z);
  };
  const x2lon = (x, z) => (x / 2 ** z) * 360 - 180;
  const y2lat = (y, z) => (Math.atan(Math.sinh(Math.PI * (1 - (2 * y) / 2 ** z))) * 180) / Math.PI;
  const tileBbox = (z, x, y) => [x2lon(x, z), y2lat(y + 1, z), x2lon(x + 1, z), y2lat(y, z)];

  function visibleTiles() {
    const z = Math.max(MIN_TZ, Math.min(MAX_TZ, Math.floor(map.getZoom())));
    const b = map.getBounds();
    const x0 = lon2x(Math.max(-180, b.getWest()), z), x1 = lon2x(Math.min(179.999, b.getEast()), z);
    const y0 = lat2y(b.getNorth(), z), y1 = lat2y(b.getSouth(), z);
    const tiles = [];
    for (let x = x0; x <= x1; x++) for (let y = y0; y <= y1; y++) tiles.push([z, x, y]);
    return tiles;
  }

  // Tile in cache per questa posizione: la tile stessa o un antenato con tutti i punti.
  function cached(z, x, y) {
    const own = cache.get(`${z}/${x}/${y}`);
    if (own) return own;
    for (let dz = 1; z - dz >= MIN_TZ; dz++) {
      const anc = cache.get(`${z - dz}/${x >> dz}/${y >> dz}`);
      if (anc && !anc.clustered) return anc;
    }
    return null;
  }

  function remember(key, value) {
    cache.delete(key);
    cache.set(key, value);
    while (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value);
  }

  async function fetchTile(z, x, y) {
    const key = `${z}/${x}/${y}`;
    if (pending.has(key)) return;
    pending.add(key);
    try {
      const q = new URLSearchParams({ bbox: tileBbox(z, x, y).map((v) => v.toFixed(6)).join(","),
                                      limit: String(z >= POINTS_FROM_TZ ? TILE_LIMIT : 1), grid: String(GRID) });
      const fc = await UI.getJSON(`${API}/v1/places?${q}`);
      if (generation !== null && fc.generation !== generation) cache.clear(); // nuovi dati sul server
      generation = fc.generation;
      remember(key, { clustered: !!fc.clustered, features: fc.features });
      failed = null;
    } catch (err) {
      console.error(key, err);
      failed = err;
    } finally {
      pending.delete(key);
    }
  }

  let loads = 0, failed = null;
  // Una mappa vuota sembra senza uffici: se il server non risponde lo dice, con "Riprova".
  let warned = false;
  function showFailure() {
    if (!failed && !warned) return;
    warned = !!failed;
    UI.dataError(failed, () => { loadStatus(); loadStats(); update(); });
  }
  async function update() {
    const tiles = visibleTiles();
    const missing = tiles.filter(([z, x, y]) => !cached(z, x, y));
    render();
    if (!missing.length) return;
    const loading = document.getElementById("loading");
    loading.hidden = false;
    loads++;
    // Al massimo 6 richieste in parallelo.
    const queue = missing.slice();
    await Promise.all(Array.from({ length: Math.min(6, queue.length) }, async () => {
      while (queue.length) {
        await fetchTile(...queue.shift());
        render();
      }
    }));
    if (--loads === 0) { loading.hidden = true; showFailure(); }
  }

  // ---------------------------------------------------------------- disegno
  const markers = new Map(); // chiave aggregato -> marker HTML
  let hoverPopup = null;

  // Direzione (gradi da nord, in senso orario) da a verso b, in proiezione mercatore.
  function bearing(a, b) {
    const pa = maplibregl.MercatorCoordinate.fromLngLat(a), pb = maplibregl.MercatorCoordinate.fromLngLat(b);
    return (Math.atan2(pb.x - pa.x, -(pb.y - pa.y)) * 180) / Math.PI;
  }

  function addLink(out, id, mtype, from, to, alt) {
    const far = new maplibregl.LngLat(...from).distanceTo(new maplibregl.LngLat(...to)) > FAR_M;
    const props = { id, match_type: mtype, alt, far };
    out.links.push({ type: "Feature", properties: props, geometry: { type: "LineString", coordinates: [from, to] } });
    out.osmpos.push(UI.withPoint({ type: "Feature", properties: props, geometry: { type: "Point", coordinates: to } }));
    // l0: lunghezza della linea in pixel a zoom 0 (mondo di 512 px), per nascondere la punta se non ci sta.
    const pa = maplibregl.MercatorCoordinate.fromLngLat(from), pb = maplibregl.MercatorCoordinate.fromLngLat(to);
    const l0 = Math.hypot(pb.x - pa.x, pb.y - pa.y) * 512;
    out.arrows.push({ type: "Feature", properties: { ...props, rot: bearing(from, to) - 90, l0 },
      geometry: { type: "Point", coordinates: to } });
  }

  function render() {
    const seen = new Set();
    const points = [], out = { links: [], arrows: [], osmpos: [] };
    const clusters = [];
    const used = new Set();
    for (const [z, x, y] of visibleTiles()) {
      const t = cached(z, x, y);
      if (!t || used.has(t)) continue;
      used.add(t);
      if (t.clustered) {
        t.features.forEach((f, i) => clusters.push([`${z}/${x}/${y}/${i}`, f]));
        continue;
      }
      for (const f of t.features) {
        const p = f.properties;
        if (seen.has(p.id) || !passes(p.kind, p.match_type, p.tag_status, p.ambiguous)) continue;
        seen.add(p.id);
        // Sbiadita solo se è disegnata nella posizione approssimativa (non su quella di OSM).
        points.push(UI.withPoint({ ...f, properties: { ...p, vague: p.approx && !p.osm } }));
        if (!p.poste || p.poste.lon == null || p.approx) continue;
        const from = [p.poste.lon, p.poste.lat];
        if (p.osm) addLink(out, p.id, p.match_type, from, [p.osm.lon, p.osm.lat], false);
        // Punto ambiguo: una freccia verso ogni altro candidato OSM.
        if (p.ambiguous) for (const c of p.candidates || []) addLink(out, p.id, p.match_type, from, [c.lon, c.lat], true);
      }
    }
    renderClusters(clusters); // non hanno bisogno della mappa di base
    inView = { points, clustered: clusters.length > 0 };
    if (points.length || markers.size) UI.drawn();
    UI.refreshObjects();
    if (!map.getSource("stations")) return;
    map.getSource("stations").setData({ type: "FeatureCollection", features: points });
    for (const k of ["links", "arrows", "osmpos"]) map.getSource(k).setData({ type: "FeatureCollection", features: out[k] });
  }

  // Elenco dei punti nella vista, per chi usa la tastiera o un lettore di schermo.
  let inView = { points: [], clustered: false };
  function listRows() {
    const b = map.getBounds(), rows = [];
    for (const { properties: p } of inView.points) {
      if (!b.contains([p.lon, p.lat])) continue;
      const tags = p.tag_status === "missing" || p.tag_status === "conflict" ? NAME[p.tag_status] : null;
      rows.push({ id: p.id, title: titleOf(p.kind, p.poste, p.osm), at: [p.lon, p.lat], color: COLOR[p.match_type], mark: MARK[p.match_type],
        sub: [p.kind === "ufficio" ? null : p.kind === "cassetta" && !p.poste?.["@indirizzo"] ? null : KIND_NAME[p.kind], NAME[p.match_type], tags, p.ambiguous ? "Ambiguo" : null].filter(Boolean).join(" · ") });
    }
    return rows.length || !inView.clustered ? rows : "Avvicinati per vedere i singoli punti";
  }
  // Uffici: il nome di Poste ("Milano 32"); cassette: l'indirizzo, perché non hanno un nome.
  function titleOf(kind, poste, osm) {
    const nome = poste?.["@nome"];
    if (kind === "ufficio") return nome ? `Ufficio postale ${nome}` : osm?.name || KIND_NAME[kind];
    if (kind === "cassetta") return poste?.["@indirizzo"] || osm?.name || KIND_NAME[kind];
    return nome || osm?.name || KIND_NAME[kind];
  }
  UI.setObjects({ title: "Punti nella vista", rows: listRows, open: (row) => openPopup(row.id, row.at) });

  const MIN_SPACING = 110; // distanza minima in px tra i centri di due aggregati
  const pieRadius = (total) => Math.round(21 + 7 * Math.log10(total + 1));

  // Unisce gli aggregati che sullo schermo si sovrapporrebbero, così la mappa
  // resta leggibile a qualsiasi zoom (anche tra tile diverse).
  function mergeOnScreen(clusters) {
    const items = [];
    for (const [, f] of clusters) {
      const counts = {}, tags = {};
      const kinds = {};
      let total = 0, amb = 0;
      for (const [key, n] of Object.entries(f.properties.counts)) {
        const [k, m, t, a] = parseCombo(key);
        if (!n || !passes(k, m, t, a)) continue;
        counts[m] = (counts[m] || 0) + n;
        tags[t || "none"] = (tags[t || "none"] || 0) + n;
        if (a) amb += n;
        kinds[k] = (kinds[k] || 0) + n;
        total += n;
      }
      if (!total) continue;
      const [lon, lat] = f.geometry.coordinates;
      const pt = map.project([lon, lat]);
      items.push({ lon, lat, x: pt.x, y: pt.y, counts, tags, amb, kinds, total });
    }
    items.sort((a, b) => b.total - a.total);
    const kept = [];
    for (const it of items) {
      const host = kept.find((k) => Math.hypot(k.x - it.x, k.y - it.y) <
        Math.max(MIN_SPACING, pieRadius(k.total) + pieRadius(it.total) + 12));
      if (!host) { kept.push(it); continue; }
      const w = host.total + it.total;
      host.lon = (host.lon * host.total + it.lon * it.total) / w;
      host.lat = (host.lat * host.total + it.lat * it.total) / w;
      host.x = (host.x * host.total + it.x * it.total) / w;
      host.y = (host.y * host.total + it.y * it.total) / w;
      for (const [t, n] of Object.entries(it.counts)) host.counts[t] = (host.counts[t] || 0) + n;
      for (const [t, n] of Object.entries(it.tags)) host.tags[t] = (host.tags[t] || 0) + n;
      host.amb += it.amb;
      for (const [k, n] of Object.entries(it.kinds)) host.kinds[k] = (host.kinds[k] || 0) + n;
      host.total = w;
    }
    return kept;
  }

  function renderClusters(clusters) {
    const keep = new Set();
    for (const c of mergeOnScreen(clusters)) {
      const counts = MATCH.map(([t]) => [t, c.counts[t] || 0]).filter(([, n]) => n > 0);
      const total = c.total, center = [c.lon, c.lat];
      const sig = `${c.lon.toFixed(5)},${c.lat.toFixed(5)}|${counts.map(([t, n]) => t + n).join(",")}|` +
        `${Object.entries(c.tags).map(([t, n]) => t + n).join(",")}|${c.amb}|${KIND.map(([k]) => c.kinds[k] || 0).join(",")}`;
      keep.add(sig);
      if (markers.has(sig)) continue;
      const el = pieElement(counts, c.tags, c.amb, total);
      const [top, topN] = counts.reduce((a, b) => (b[1] > a[1] ? b : a));
      const label = `${kindsText(c.kinds)}: ${PCT0.format(topN / total)} ${NAME[top]}. Ingrandisci`;
      const hide = () => { hoverPopup?.remove(); hoverPopup = null; };
      const details = () => {
        hide();
        hoverPopup = new maplibregl.Popup({ closeButton: false, offset: el.offsetWidth / 2 + 4, className: "pie-popup", focusAfterOpen: false })
          .setLngLat(center).setHTML(pieDetails(counts, c.tags, c.amb, c.kinds, total)).addTo(map);
      };
      el.addEventListener("click", (e) => {
        e.stopPropagation();
        hide();
        map.getCanvas().focus({ preventScroll: true }); // l'aggregato sparisce: si continua dalla mappa
        map.easeTo({ center, zoom: Math.min(map.getZoom() + 2, 16) });
      });
      // Al tocco: solo ingrandimento.
      el.addEventListener("pointerenter", (e) => { if (e.pointerType === "mouse" && HOVER.matches) details(); });
      el.addEventListener("pointerleave", hide);
      el.addEventListener("focus", () => { if (el.matches(":focus-visible")) details(); });
      el.addEventListener("blur", hide);
      markers.set(sig, new maplibregl.Marker({ element: el }).setLngLat(center).addTo(map));
      el.setAttribute("aria-label", label); // dopo addTo, che scrive "Map marker"
    }
    for (const [sig, m] of markers) {
      if (!keep.has(sig)) { m.remove(); markers.delete(sig); }
    }
  }

  // Grafico ad anelli concentrici con il totale al centro:
  //  esterno = abbinamento, centrale = stato dei tag, interno = punti ambigui.
  const PIE_TAG_COLOR = { ...TAG_COLOR, none: "var(--line)" };
  function ring(r, outer, inner, parts, total) {
    let angle = -Math.PI / 2, out = "";
    const p = (rad, a) => `${(r + rad * Math.cos(a)).toFixed(2)} ${(r + rad * Math.sin(a)).toFixed(2)}`;
    for (const [color, n] of parts) {
      const frac = n / total;
      if (frac <= 0) continue;
      if (frac >= 0.9999) {
        out += `<circle cx="${r}" cy="${r}" r="${(outer + inner) / 2}" fill="none" stroke="${color}" stroke-width="${outer - inner}"/>`;
        break;
      }
      const a1 = angle + frac * 2 * Math.PI, large = frac > 0.5 ? 1 : 0;
      out += `<path d="M ${p(outer, angle)} A ${outer} ${outer} 0 ${large} 1 ${p(outer, a1)} L ${p(inner, a1)} A ${inner} ${inner} 0 ${large} 0 ${p(inner, angle)} Z" fill="${color}"/>`;
      angle = a1;
    }
    return out;
  }

  function pieElement(counts, tags, amb, total) {
    const r = pieRadius(total); // raggio in px
    const r1 = r * 0.74, r2 = r * 0.56, r3 = r * 0.47; // limiti degli anelli
    const tagParts = TAGS.map(([t]) => [PIE_TAG_COLOR[t], tags[t] || 0]);
    const paths = ring(r, r, r1 + 1, counts.map(([t, n]) => [COLOR[t], n]), total)
      + ring(r, r1, r2 + 1, tagParts, total)
      + `<circle cx="${r}" cy="${r}" r="${(r2 + r3) / 2}" class="track" stroke-width="${r2 - r3}"/>`
      + ring(r, r2, r3, [[AMB_COLOR, amb]], total);
    const size = r * 2;
    const el = document.createElement("button");
    el.type = "button";
    el.className = "pie";
    el.innerHTML = `<svg aria-hidden="true" width="${size}" height="${size}" viewBox="0 0 ${size} ${size}">
      <circle cx="${r}" cy="${r}" r="${r}" class="bg"/>${paths}
      <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central" font-size="${Math.max(10, Math.round(r3 * 0.68))}">${UI.num(total)}</text></svg>`;
    return el;
  }

  const kindsText = (kinds) => KIND.filter(([k]) => kinds[k]).map(([k]) => count(k, kinds[k])).join(", ");
  function pieDetails(counts, tags, amb, kinds, total) {
    const row = (sw, name, n) => `<tr><td>${sw}${name}</td><td class="n">${PCT.format(n / total)}</td><td class="n">${UI.num(n)}</td></tr>`;
    const m = counts.slice().sort((a, b) => b[1] - a[1]).map(([t, n]) => row(UI.swatch(COLOR[t], MARK[t]), NAME[t], n)).join("");
    const t = TAGS.filter(([k]) => tags[k]).map(([k]) => row(UI.ring(TAG_COLOR[k], k), NAME[k], tags[k])).join("");
    const a = amb ? row(`<span class="sw halo"></span>`, "Ambiguo", amb) : "";
    const part = (name, rows) => (rows ? `<tr class="ring-name"><td colspan="3">Anello ${name}</td></tr>${rows}` : "");
    return `<div class="pie-details"><b>${kindsText(kinds)}</b>
      <table>${part("esterno", m)}${part("medio", t)}${part("interno", a)}</table>
      <div class="hint">Clic per ingrandire</div></div>`;
  }

  // ---------------------------------------------------------------- popup stazione
  // ---------------------------------------------------------------- editor
  // I dati di Poste non hanno una licenza aperta: codice, orari e telefono non vengono mai
  // proposti. Per un punto da aggiungere si preparano solo i tag che dicono che cos'è.
  const BASE = {
    ufficio: { amenity: "post_office", operator: "Poste Italiane", "operator:wikidata": "Q495026" },
    cassetta: { amenity: "post_box", operator: "Poste Italiane", "operator:wikidata": "Q495026" },
    locker: { amenity: "parcel_locker", brand: "PuntoPoste", "brand:wikidata": "Q110748322", operator: "Poste Italiane", "operator:wikidata": "Q495026" },
  };
  const CHANGESET = { comment: "Uffici postali, cassette e locker verificati sul posto", source: "survey" };
  const tagText = (tags) => Object.entries(tags).map(([k, v]) => `${k}=${v}`).join("\n");
  const josmTagParam = (tags) => encodeURIComponent(Object.entries(tags).map(([k, v]) => `${k}=${v}`).join("|"));
  const idHash = (extra) => new URLSearchParams({ ...extra, ...CHANGESET }).toString().replace(/\+/g, "%20");
  const JOSM = "http://127.0.0.1:8111";

  // JOSM: scarica l'area (con commento e fonte del changeset), poi esegue il comando.
  async function josm(lat, lon, then) {
    const d = 0.0008;
    const f = (v) => (+v).toFixed(6);
    const q = new URLSearchParams({ left: f(lon - d), right: f(+lon + d), bottom: f(lat - d), top: f(+lat + d),
      changeset_comment: CHANGESET.comment, changeset_source: CHANGESET.source });
    try {
      await fetch(`${JOSM}/load_and_zoom?${q}${then.select ? `&select=${then.select}` : ""}${then.addtags ? `&addtags=${then.addtags}` : ""}`, { mode: "no-cors" });
      if (then.addNode) await fetch(`${JOSM}/add_node?lon=${lon}&lat=${lat}&addtags=${then.addNode}`, { mode: "no-cors" });
      return true;
    } catch (err) {
      return false;
    }
  }

  // Pulsanti nel popup/pannello (delegati: il contenuto viene ricreato a ogni apertura).
  document.addEventListener("click", async (e) => {
    const b = e.target.closest("[data-josm],[data-copy]");
    if (!b) return;
    e.preventDefault();
    if (b.dataset.copy != null) {
      // Prima copia (la pagina deve avere il focus), poi apri iD in una nuova scheda.
      let ok = true;
      try { await navigator.clipboard.writeText(b.dataset.copy); } catch (err) { ok = false; }
      if (b.dataset.open) {
        const win = window.open(b.dataset.open, "_blank");
        if (win) win.opener = null; else location.href = b.dataset.open;
      }
      flash(b, ok ? (b.dataset.open ? "Tag copiati: incollali in iD ✓" : "Copiati ✓") : "Copia dei tag non riuscita");
      return;
    }
    const o = JSON.parse(b.dataset.josm);
    flash(b, (await josm(o.lat, o.lon, o)) ? "Inviato a JOSM ✓" : "JOSM non risponde (controllo remoto attivo?)");
  });

  // ---------------------------------------------------------------- confronto tag
  // Lo stato di ogni tag arriva dal server (stesse regole usate per le categorie):
  // in conflitto, mancante su OSM, equivalente, uguale.
  const STATES = {
    conflict: { icon: "≠", label: "In conflitto", many: "in conflitto", order: 0 },
    missing: { icon: "+", label: "Manca su OSM", many: "mancano su OSM", order: 1 },
    equiv: { icon: "≈", label: "Equivalente", many: "equivalenti", order: 4 },
    same: { icon: "✓", label: "Uguale", many: "uguali", order: 5 },
    osm: { icon: "·", label: "Solo su OSM", order: 6 },
    unknown: { icon: "?", label: "Da confrontare a mano: valore OSM troppo ricco", order: 2 },
    poste: { icon: "·", label: "Solo nei dati di Poste", order: 7 },
    info: { icon: "·", label: "Non confrontato", order: 8 },
  };

  // Valori lunghi: a capo dopo i separatori invece che a metà parola.
  // Un orario non va a capo dentro "13:35".
  const breakable = (v) => esc(v).replace(/[_/;@.](?=[^\s;])|:(?=[^\s;\d])/g, "$&<wbr>");

  const NOT_COMPARED = new Set(["atm", "internet_access", "operator:wikidata", "brand:wikidata"]);
  function diffTable(ptags, otags, serverDiff, hasPoste, hasOsm) {
    const keys = [...new Set([...Object.keys(ptags), ...Object.keys(otags)])];
    if (!keys.length) return "";
    const rows = keys.map((k) => {
      const d = serverDiff[k], pv = ptags[k], ov = otags[k] ?? d?.[1]; // OSM può averlo sotto un'altra chiave (contact:phone)
      let st;
      if (!hasOsm) st = "poste";
      else if (d) st = { diff: "conflict" }[d[2]] || d[2] || "conflict"; // [poste, osm, stato]
      else if (NOT_COMPARED.has(k) && pv != null) st = "info";
      else if (pv == null) st = "osm";
      else if (ov == null) st = "poste";
      else st = String(pv).trim() === String(ov).trim() ? "same" : "equiv";
      return { k, st: STATES[st] ? st : "conflict", pv, ov };
    }).sort((a, b) => STATES[a.st].order - STATES[b.st].order || a.k.localeCompare(b.k));
    const counts = {};
    rows.forEach((r) => (counts[r.st] = (counts[r.st] || 0) + 1));
    const summary = hasPoste && hasOsm ? ["conflict", "missing", "equiv", "same"].filter((s) => counts[s])
      .map((s) => `<span class="chip ${s}">${STATES[s].icon} ${counts[s]} ${counts[s] === 1 ? STATES[s].label.toLowerCase().replace("osm", "OSM") : STATES[s].many}</span>`).join("") : "";
    const none = '<span class="none">—</span>';
    const both = hasPoste && hasOsm; // con una fonte sola non c'è nulla da confrontare
    const body = rows.map((r) => `<tr class="${r.st}" title="${STATES[r.st].label}">
        <th>${wikiKey(r.k, r.ov ?? r.pv)}</th>
        ${hasPoste ? `<td>${r.pv == null ? none : breakable(r.pv)}</td>` : ""}
        ${hasOsm ? `<td>${r.ov == null ? none : breakable(r.ov)}</td>` : ""}
        ${both ? `<td class="st"><span aria-hidden="true">${STATES[r.st].icon}</span><span class="sr-only">${STATES[r.st].label}</span></td>` : ""}</tr>`).join("");
    return `${summary ? `<div class="chips">${summary}</div>` : ""}
      <table class="diff-table"><tr><th>Tag</th>${hasPoste ? "<th>Poste</th>" : ""}${hasOsm ? "<th>OSM</th>" : ""}${both ? '<th class="st">Stato</th>' : ""}</tr>${body}</table>`;
  }

  function badges(d) {
    const out = [UI.badge(NAME[d.match_type], COLOR[d.match_type], DESC[d.match_type])];
    if (d.tag_status) out.push(UI.badge(NAME[d.tag_status], d.tag_status === "ok" ? COLOR.near : TAG_COLOR[d.tag_status], DESC[d.tag_status]));
    if (d.ambiguous) out.push(UI.badge("Ambiguo", AMB_COLOR, AMB_DESC));
    return out.join(" ");
  }

  const station = (id) => UI.getJSON(`${API}/v1/places/${encodeURIComponent(id)}`);
  // Nell'indirizzo: ?r=n123 per gli oggetti solo su OSM, ?r=uff:42002 per quelli di Poste.
  const toLink = (id) => id.replace(/^osm:/, "");
  const fromLink = (r) => (/^[nwr]\d+$/.test(r) ? "osm:" + r : r);
  async function openLinked(r) {
    try {
      const f = await station(fromLink(r));
      const at = f.geometry.coordinates;
      map.jumpTo({ center: at, zoom: Math.max(map.getZoom(), 16) });
      openPopup(f.properties.id, at);
    } catch (err) {
      if (err.status === 404) UI.notice("Il punto del collegamento non c'è più", "Chiudi", () => UI.notice());
      else UI.dataError(err, () => openLinked(r));
    }
  }

  async function openPopup(id, lngLat) {
    const popup = UI.openDetails(lngLat, () => select(""), toLink(id));
    select(id);
    let data;
    try {
      data = (await station(id)).properties;
    } catch (err) {
      popup.setHTML(`Impossibile caricare i dettagli: ${esc(err.message)}`);
      return;
    }
    const poste = data.poste, osm = data.osm, diff = data.diff || {}, kind = data.kind;
    const all = poste ? poste.tags : {}, otags = osm?.tags || {};
    // Solo i tag OSM: niente chiavi interne (@...).
    const ptags = Object.fromEntries(Object.entries(all).filter(([k]) => !k.startsWith("@")));
    const table = diffTable(ptags, otags, diff, !!poste, !!osm);
    // Senza una posizione precisa di Poste si usa quella di OSM.
    const [lon, lat] = poste && !(data.approx && osm) ? [poste.lon, poste.lat] : [osm.lon, osm.lat];
    const links = [];
    let editors = "";
    if (osm) {
      const t = OSM_TYPE[osm.type];
      links.push(`<a href="${osm.url}" target="_blank" rel="noopener">OSM ${t}/${osm.id}</a>`);
      const todo = poste ? data.tag_status !== "ok" : data.note;
      editors = UI.editButtons(t, osm.id, [osm.lon, osm.lat], CHANGESET, { plain: !todo });
    } else {
      const tags = BASE[kind];
      // Con una posizione approssimativa il punto va cercato a mano: solo i tag, da incollare.
      editors = `<div class="editors">${data.approx ? `<button type="button" class="ed primary" data-copy="${esc(tagText(tags))}">Copia i tag di base</button>`
        : `<button type="button" class="ed primary" data-open="${esc(`https://www.openstreetmap.org/edit?editor=id#${idHash({ map: `20/${lat}/${lon}` })}`)}"
          data-copy="${esc(tagText(tags))}" title="Apre iD sul punto e copia i tag di base: aggiungi un punto e incollali nella vista testo dei tag">Aggiungi in iD con i tag di base</button>
          <button type="button" class="ed" data-josm="${esc(JSON.stringify({ lat, lon, addNode: josmTagParam(tags) }))}">Aggiungi in JOSM</button>`}</div>`;
    }
    const cands = (data.candidates || []).map((c) =>
      `<li><a href="https://www.openstreetmap.org/${OSM_TYPE[c.osm_type]}/${c.osm_id}" target="_blank" rel="noopener">${OSM_TYPE[c.osm_type]}/${c.osm_id}</a>
       · ${UI.num(c.distance_m)} m${c.name ? ` · ${esc(c.name)}` : ""}${c.taken ? " · già abbinato a un altro punto" : ""}</li>`).join("");
    const candTitle = data.ambiguous ? "Altri candidati OSM altrettanto plausibili" : "Oggetti OSM più vicini";
    const title = titleOf(kind, poste && all, osm && otags);
    const sub = [title.startsWith(KIND_NAME[kind]) ? null : KIND_NAME[kind], all.ref].filter(Boolean).join(" · ");
    const where = [kind === "cassetta" ? null : all["@indirizzo"], [all["@cap"], all["@citta"], all["@provincia"] && `(${all["@provincia"]})`].filter(Boolean).join(" ")].filter(Boolean).join(", ");
    const days = (all["@incerti"] || "").split(",").filter(Boolean).map((d) => DAY_NAME[d]);
    popup.setHTML(`<div class="popup">
      <h2>${esc(title)} <span class="h-sub">${esc(sub)}</span></h2>
      ${where ? `<div class="addr">${esc(where)}</div>` : ""}
      <div class="badges">${badges(data)}</div>
      <div>${data.note?.why === "no_list" ? "Su OpenStreetMap" : matchText(kind, data.match_type)}${data.distance_m != null ? ` · <b>${UI.num(data.distance_m)} m</b> di distanza` : ""}</div>
      ${noteHTML(data.note, kind)}
      ${all["@chiuso"] ? `<div class="warn">Sulla mappa di Poste risulta chiuso per tutta la settimana: può essere in ristrutturazione o chiuso del tutto.</div>` : ""}
      ${data.approx ? `<div class="warn">${osm ? "Poste non ha una posizione precisa: sulla mappa è mostrata quella di OSM."
        : "Posizione approssimativa: Poste ha messo più punti nello stesso posto. Cerca l'indirizzo prima di aggiungerlo."}</div>` : ""}
      ${data.match_type === "poste_only" && !data.approx ? `<div class="muted">Vai a vedere prima di aggiungerlo: posizione e dati di Poste non sono verificati e non si possono copiare.</div>` : ""}
      ${links.length ? `<div class="links">${links.join("")}</div>` : ""}
      ${editors}
      ${table}
      ${days.length && ptags.opening_hours ? `<div class="muted">Non confrontato l'orario di ${esc(days.join(" e "))}: nella settimana dei dati c'era una festività.</div>` : ""}
      ${cands ? `<div class="cands"><b>${candTitle}</b><ul>${cands}</ul></div>` : ""}
    </div>`);
  }
  // La spiegazione della legenda vale per tutti i tipi: qui solo le distanze di questo.
  const NEAR_M = { ufficio: 75, cassetta: 50, locker: 50 };
  const matchText = (kind, m) => (m === "near" ? `Su OSM entro ${NEAR_M[kind]} m`
    : m === "probable" ? (kind === "ufficio" ? "Su OSM più lontano, ma senza altri uffici più adatti" : `Su OSM entro 150 m`) : DESC[m]);
  const DAY_NAME = { Mo: "lunedì", Tu: "martedì", We: "mercoledì", Th: "giovedì", Fr: "venerdì", Sa: "sabato", Su: "domenica" };
  // Perché un punto è solo su OSM, quando lo dice il suo codice.
  function noteHTML(n, kind) {
    if (!n) return "";
    if (n.why === "no_list") return `<div class="muted">Non è confrontato: l'elenco dei locker di Poste non è ancora stato letto.</div>`;
    if (n.why === "unlisted") return `<div class="warn">Il codice ${esc(n.ref)} non è nell'elenco di Poste: ${kind === "ufficio" ? "l'ufficio può essere chiuso" : "la cassetta può essere stata rimossa"}, o il codice è cambiato.</div>`;
    return `<div class="warn">Il codice ${esc(n.ref)} è anche su <a href="https://www.openstreetmap.org/${OSM_TYPE[n.osm_type]}/${n.osm_id}" target="_blank" rel="noopener">un altro oggetto OSM</a>, abbinato al suo posto.</div>`;
  }

  // ---------------------------------------------------------------- stato e totali
  const fmtDate = (s) => (s ? DATE_FMT.format(new Date(s)) : "sconosciuto");
  const fmtDay = (d) => DAY_FMT.format(new Date(d));
  // Quota dei punti di Poste trovata su OSM, compresi quelli senza posizione.
  function showCompleteness(c) {
    if (!c?.poste_total) return;
    const found = MATCH.reduce((n, [t]) => n + (/_only$/.test(t) ? 0 : c.counts?.[t] || 0), 0);
    // Solo i tipi di cui c'è l'elenco di Poste.
    const read = KIND.filter(([k]) => c.poste_kinds?.[k]).map(([k]) => KIND_MANY[k][1]);
    UI.setCompleteness(found, c.poste_total, `${read.join(", ").replace(/, ([^,]+)$/, " e $1")} di Poste su OSM`);
    for (const [k, , , desc] of KIND) {
      const total = c.poste_kinds?.[k];
      if (!total) continue;
      const on = Object.entries(c.combos || {}).reduce((n, [key, v]) => { const [kk, m] = parseCombo(key); return n + (kk === k && !/_only$/.test(m) ? v : 0); }, 0);
      legendItems["k:" + k].querySelector(".tip").textContent = `${desc}. Poste ne ha ${UI.num(total)}: ${PCT0.format(on / total)} su OSM`;
    }
  }
  async function loadStatus() {
    try {
      const s = await (await fetch(`${API}/v1/status`)).json();
      const lagMin = s.osm?.data_timestamp ? (Date.now() - new Date(s.osm.data_timestamp)) / 60000 : Infinity;
      const errors = Object.keys(s.errors || {});
      let state, text;
      if (errors.length) { state = "bad"; text = "Problema di aggiornamento: " + errors.join(", "); }
      else if (s.osm?.feed_status && s.osm.feed_status !== "ready") { state = "updating"; text = "Importazione dei dati OSM in corso"; }
      else if (!s.conflation || (s.pending_rebuild && lagMin > 30)) { state = "updating"; text = "Aggiornamento dei dati OSM in corso"; }
      else { state = "ok"; text = "Dati aggiornati"; }
      showCompleteness(s.conflation);
      const c = s.conflation || {}, unplaced = Object.values(c.unplaced || {}).reduce((a, b) => a + b, 0);
      const lists = KIND.map(([k]) => {
        const p = s.poste?.[k];
        return `<div>${p ? `${esc(count(k, p.count))} di Poste, dati del ${esc(fmtDay(p.collected_at))}${p.source === "alltheplaces" ? " (tramite All The Places)" : ""}`
          : `${KIND_NAME[k]}: dati di Poste non ancora letti`}</div>`;
      }).join("");
      UI.setStatus(state, text, `${lists}
        ${unplaced ? `<div><a href="${esc(API)}/v1/unplaced" target="_blank" rel="noopener">${UI.num(unplaced)} senza posizione</a>, non trovati su OSM: non sono sulla mappa</div>` : ""}
        <div>Dati OSM aggiornati al: ${fmtDate(s.osm?.data_timestamp)}</div>
        <div>Confronto aggiornato ai dati OSM del: ${fmtDate(s.current_as_of || s.conflation?.built_at)}</div>
        <div>Ultimo ricalcolo: ${fmtDate(s.conflation?.built_at)}</div>
        ${s.warnings?.length ? `<div>${esc(s.warnings.map((w) => w.message).join("; "))}</div>` : ""}`);
    } catch (err) {
      UI.setStatus("bad", "API non raggiungibile", `<div>${esc(API)}</div>`);
    }
  }

  // Numeri della legenda: i tipi in tutta Italia, il resto solo per i tipi scelti.
  let combos = null;
  async function loadStats() {
    try {
      combos = (await (await fetch(`${API}/v1/stats`)).json()).combos;
      showCounts();
    } catch (err) { /* i totali sono facoltativi */ }
  }
  function showCounts() {
    if (!combos) return;
    const n = {};
    const add = (key, v) => (n[key] = (n[key] || 0) + v);
    for (const [key, v] of Object.entries(combos)) {
      const [k, m, t, a] = parseCombo(key);
      add("k:" + k, v);
      if (!enabled.has("k:" + k)) continue;
      add("m:" + m, v);
      add("t:" + (t || "none"), v);
      if (a) add("a", v);
    }
    for (const [key, btn] of Object.entries(legendItems)) btn.querySelector(".lg-n").textContent = UI.num(n[key] || 0);
    ambRow.querySelector(".lg-n").textContent = UI.num(n.a || 0);
  }

  map.on("moveend", update);
  update();
  if (UI.linkedId) openLinked(UI.linkedId);
  loadStatus();
  loadStats();
  setInterval(() => { loadStatus(); loadStats(); }, 5 * 60 * 1000);
})();
