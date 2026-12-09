package server

import (
	"net/http"
	"testing"
)

func TestQueryLanguage(t *testing.T) {
	tests := map[string]string{
		// German
		"Bewerbungsfristen Masterstudium Universität Osnabrück":     "de",
		"Wie beantrage ich ein Urlaubssemester in Niedersachsen?":   "de",
		"Promotionsordnung Fachbereich Humanwissenschaften":         "de",
		"Barrierefreiheit Lehrveranstaltungen Hochschule Leitfaden": "de",
		"Bundestag aktuelle Gesetzesvorhaben Bildung":               "de",
		"Wie richte ich SSH Schlüssel unter Windows ein?":           "de",
		"Linux Festplatte voll finden welche Ordner groß sind":      "de",
		"Stadtbibliothek Osnabrück Öffnungszeiten":                  "de",
		// English
		"University of Osnabrück international students housing":   "en",
		"how to cite a website in APA 7th edition":                 "en",
		"inflation rate euro area latest figures":                  "en",
		"PostgreSQL index for JSONB containment queries":           "en",
		"Kubernetes liveness vs readiness probe":                   "en",
		"git rebase interactive squash commits":                    "en",
		"top Super Metroid Randomizer players world records names": "en",
		// no clear signal
		"Mensa Speiseplan":             "",
		"Super Metroid Map Rando 2026": "",
		"Opencast video upload API":    "",
		"":                             "",
	}
	for q, want := range tests {
		if got := queryLanguage(q); got != want {
			t.Errorf("queryLanguage(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestSearchMarketChoice(t *testing.T) {
	tests := []struct {
		country, query, def string
		fromQuery           bool
		want                string
	}{
		{"", "how to cite a website", "de-de", true, "en-us"},
		{"", "Wie beantrage ich ein Urlaubssemester?", "de-de", true, "de-de"},
		{"", "Mensa Speiseplan", "de-de", true, "de-de"},              // no signal: def
		{"", "best practices for the thesis", "en-gb", true, "en-gb"}, // English def stays
		{"", "Wie richte ich SSH Schlüssel ein?", "en-gb", true, "de-de"},
		{"", "how to cite a website", "de-de", false, "de-de"},       // switched off
		{"germany", "how to cite a website", "de-de", true, "de-de"}, // a known country wins
		{"us", "Wie beantrage ich ein Urlaubssemester?", "de-de", true, "en-us"},
		{"japan", "how to cite a website", "de-de", true, "en-us"}, // unknown country: like none
	}
	for _, tt := range tests {
		if got := searchMarket(tt.country, tt.query, tt.def, tt.fromQuery); got != tt.want {
			t.Errorf("searchMarket(%q, %q, %q, %v) = %q, want %q", tt.country, tt.query, tt.def, tt.fromQuery, got, tt.want)
		}
	}
}

// LibreChat sends no country, so the query decides.
func TestSearchMarketFromQuery(t *testing.T) {
	env := newEnv(t, nil)
	for query, want := range map[string]string{
		"Kubernetes liveness vs readiness probe":       "en-us",
		"Semesterbeitrag Uni Osnabrück Wintersemester": "de-de",
		"Super Metroid Map Rando 2026":                 "de-de",
	} {
		status, _, body := env.post("/search", `{"query":"`+query+`"}`)
		if status != http.StatusOK {
			t.Fatalf("status %d: %v", status, body)
		}
		calls := env.staan.calls()
		if got := calls[len(calls)-1]["market"]; got != want {
			t.Errorf("%q: market %v, want %s", query, got, want)
		}
	}

	off := newEnv(t, map[string]string{"STAAN_MARKET_FROM_QUERY": "false"})
	off.post("/search", `{"query":"Kubernetes liveness vs readiness probe"}`)
	if got := off.staan.calls()[0]["market"]; got != "de-de" {
		t.Errorf("switched off: market %v, want de-de", got)
	}
}
