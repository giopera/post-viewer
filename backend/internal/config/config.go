// Package config reads the runtime configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseURL string
	DataDir     string

	// Poste Italiane's map ("Cerca" on poste.it): its API and how gently it is
	// read. A full reading of a kind of place starts CrawlDays after the last
	// one, with CrawlDelayMS between two requests.
	PosteAPI     string
	PosteCrawl   bool
	CrawlDays    int
	CrawlDelayMS int
	// Refuse a new list smaller than this share of the previous one.
	PosteMinRatio float64
	// All The Places reads offices and post boxes every week: used until the
	// first reading of ours ends, and when ours is older than FallbackDays.
	ATPLatestURL     string
	ATPCheckInterval int
	FallbackDays     int
	// The couriers with a list of their own, read every CourierDays.
	InPostAPI    string
	FedExLocator string
	CourierDays  int

	// OpenStreetMap data comes from the OSM updater (github.com/giopera/osm-updater).
	UpdaterURL           string
	UpdaterToken         string
	OSMFeedName          string
	FeedRegisterInterval int

	// Conflation
	OfficeNearM         float64
	OfficeSameM         float64
	OfficeMatchM        float64
	BoxNearM            float64
	BoxMatchM           float64
	LockerNearM         float64
	LockerMatchM        float64
	PickupNearM         float64
	PickupMatchM        float64
	HostRefreshDays     int
	RefRadiusM          float64
	ConflateMinInterval int
	ExportsKeep         int

	// API
	CORSOrigins    string
	APIMaxFeatures int
	ListenAddr     string

	UserAgent string
}

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	if v, ok := os.LookupEnv(name); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			panic("invalid " + name + ": " + v)
		}
		return n
	}
	return def
}

func envFloat(name string, def float64) float64 {
	if v, ok := os.LookupEnv(name); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			panic("invalid " + name + ": " + v)
		}
		return f
	}
	return def
}

func Load() *Config {
	return &Config{
		DatabaseURL: env("DATABASE_URL", "postgresql://post:post@localhost:5432/geo"),
		DataDir:     env("DATA_DIR", "/data"),

		PosteAPI:         env("POSTE_API", "https://mapcollection.poste.it"),
		PosteCrawl:       env("POSTE_CRAWL", "false") == "true",
		CrawlDays:        envInt("POSTE_CRAWL_DAYS", 7),
		CrawlDelayMS:     envInt("POSTE_CRAWL_DELAY_MS", 1500),
		PosteMinRatio:    envFloat("POSTE_MIN_RATIO", 0.8),
		ATPLatestURL:     env("ATP_LATEST_URL", "https://data.alltheplaces.xyz/runs/latest.json"),
		ATPCheckInterval: envInt("ATP_CHECK_INTERVAL", 86400),
		FallbackDays:     envInt("POSTE_FALLBACK_DAYS", 21),

		InPostAPI:    env("INPOST_API", "https://api-it-points.easypack24.net"),
		FedExLocator: env("FEDEX_LOCATOR", "https://local.fedex.com/it/search"),
		CourierDays:  envInt("COURIER_DAYS", 7),

		UpdaterURL:           env("UPDATER_URL", "http://osm-updater:8000"),
		UpdaterToken:         env("UPDATER_TOKEN", ""),
		OSMFeedName:          env("OSM_FEED_NAME", "post_italy"),
		FeedRegisterInterval: envInt("FEED_REGISTER_INTERVAL", 3600),

		OfficeNearM:         envFloat("OFFICE_NEAR_M", 75),
		OfficeSameM:         envFloat("OFFICE_SAME_M", 250),
		OfficeMatchM:        envFloat("OFFICE_MATCH_M", 500),
		BoxNearM:            envFloat("BOX_NEAR_M", 50),
		BoxMatchM:           envFloat("BOX_MATCH_M", 150),
		LockerNearM:         envFloat("LOCKER_NEAR_M", 50),
		LockerMatchM:        envFloat("LOCKER_MATCH_M", 150),
		PickupNearM:         envFloat("PICKUP_NEAR_M", 75),
		PickupMatchM:        envFloat("PICKUP_MATCH_M", 150),
		HostRefreshDays:     envInt("HOST_REFRESH_DAYS", 10),
		RefRadiusM:          envFloat("REF_RADIUS_M", 5000),
		ConflateMinInterval: envInt("CONFLATE_MIN_INTERVAL", 180),
		ExportsKeep:         envInt("EXPORTS_KEEP", 14),

		CORSOrigins:    env("CORS_ORIGINS", "https://poste.giope.re,https://giopera.github.io,http://localhost:5173,http://localhost:8000"),
		APIMaxFeatures: envInt("API_MAX_FEATURES", 4000),
		ListenAddr:     env("LISTEN_ADDR", ":8000"),

		UserAgent: env("USER_AGENT", "post-viewer/0.1"),
	}
}
