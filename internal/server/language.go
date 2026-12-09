package server

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// languageMarkets maps a query language to the Staan market searched for it.
var languageMarkets = map[string]string{"de": "de-de", "en": "en-us"}

var (
	deWords = wordSet(`der die das den dem des ein eine einen einem einer eines und oder aber nicht kein keine
		ist sind war wird werden wurde hat haben wie was wer wo wann warum wieso welche welcher
		welches für mit von vom zu zum zur im am ins beim bei auf aus nach über unter vor zwischen
		gegen ohne durch um bis seit ich du er sie es wir ihr man mein meine sich auch noch nur
		sehr mehr kann können muss müssen soll gibt heute aktuell aktuelle aktuellen neue neuen
		beste besten kosten anleitung hilfe einrichten deutsch`)
	enWords = wordSet(`the of for to on with how what why when where which who is are was were be been do does
		can could should would and or not without between from by about into my your their this
		that these those its vs versus best latest new guide tutorial meaning example examples
		difference using`)
	deSuffixes    = []string{"ung", "ungen", "heit", "keit", "schaft", "lich", "isch", "nisse", "tät", "enz"}
	enSuffixes    = []string{"ing", "ness", "ship", "ments", "ies", "ers"}
	notPluralEnds = []string{"ss", "us", "is"}
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// queryLanguage returns "de", "en" or "" (no clear signal) for a search query.
//
// Function words count 2, umlauts and typical word endings 1, a plural -s
// half (German genitives end in -s too). No signal or a tie gives "", and the
// configured market decides.
func queryLanguage(q string) string {
	var de, en float64
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) })
	for _, w := range words {
		long := utf8.RuneCountInString(w) > 4
		switch {
		case deWords[w]:
			de += 2
		case enWords[w]:
			en += 2
		case strings.ContainsAny(w, "äöüß"):
			de++
		case long && hasAnySuffix(w, deSuffixes):
			de++
		case long && hasAnySuffix(w, enSuffixes):
			en++
		case long && strings.HasSuffix(w, "s") && !hasAnySuffix(w, notPluralEnds):
			en += 0.5
		}
	}
	switch {
	case de > en:
		return "de"
	case en > de:
		return "en"
	}
	return ""
}

func hasAnySuffix(w string, suffixes []string) bool {
	for _, s := range suffixes {
		if strings.HasSuffix(w, s) {
			return true
		}
	}
	return false
}
