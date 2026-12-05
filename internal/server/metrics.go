package server

import "expvar"

// Counters, published at /debug/vars.
var (
	// Staan calls by mode and outcome, e.g. "ai_201", "ai_402", "search_error".
	metricStaanCalls = expvar.NewMap("staan_calls")
	// /extract cache lookups: "hit", "miss".
	metricCache = expvar.NewMap("cache_lookups")
	// Local fetch outcomes: "ok", "timeout", "blocked", ...
	metricFetch = expvar.NewMap("fetch_outcomes")
	// Image and news requests answered without calling Staan.
	metricSkippedVariants = expvar.NewInt("skipped_variants")
	// Answered requests by endpoint and status, e.g. "search_200".
	metricRequests = expvar.NewMap("requests")
)
