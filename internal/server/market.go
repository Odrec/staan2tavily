package server

import "strings"

// markets maps Tavily's country (lowercase English name or ISO code) to a
// Staan market. Staan has no de-at or de-ch, so those use de-de.
var markets = map[string]string{
	"germany": "de-de", "de": "de-de",
	"austria": "de-de", "at": "de-de",
	"switzerland": "de-de", "ch": "de-de",
	"france": "fr-fr", "fr": "fr-fr",
	"united states": "en-us", "us": "en-us",
	"united kingdom": "en-gb", "gb": "en-gb", "uk": "en-gb",
	"canada": "en-ca", "ca": "en-ca",
	"australia": "en-au", "au": "en-au",
	"india": "en-in", "in": "en-in",
	"ireland": "en-ie", "ie": "en-ie",
	"new zealand": "en-nz", "nz": "en-nz",
	"south africa": "en-za", "za": "en-za",
	"singapore": "en-sg", "sg": "en-sg",
}

// marketFor returns the Staan market for a Tavily country, or def.
func marketFor(country, def string) string {
	c := strings.Join(strings.Fields(strings.ToLower(country)), " ")
	if m, ok := markets[c]; ok {
		return m
	}
	return def
}
