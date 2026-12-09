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

// searchMarket picks the Staan market for a search. A known country wins.
// Without one, def is used, unless fromQuery is set and the query is clearly
// in another language than def. Staan returns pages only in its market's
// language, LibreChat sends no country, and models search in English as
// often as in German.
func searchMarket(country, query, def string, fromQuery bool) string {
	if m := marketFor(country, ""); m != "" {
		return m
	}
	if fromQuery {
		if lang := queryLanguage(query); lang != "" && !strings.HasPrefix(def, lang+"-") {
			return languageMarkets[lang]
		}
	}
	return def
}
