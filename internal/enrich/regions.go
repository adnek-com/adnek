package enrich

// regionCode returns the ISO 3166-2 code of a subdivision ("DE-BY"), which the web app joins with
// its map geometry. MaxMind databases carry the code (iso "BY"); DB-IP Lite only has names, so
// those go through subdivisionCodes. Anything else keeps the English name, as before.
// ponytail: names only for the countries with map geometry (DE, AT, CH, US); extend the table
// (or use a MaxMind DB) when more countries get admin-1 maps.
func regionCode(country, iso, name string) string {
	switch {
	case country == "":
		return name
	case iso != "":
		return country + "-" + iso
	}
	if c, ok := subdivisionCodes[country+"|"+name]; ok {
		return country + "-" + c
	}
	return name
}

// subdivisionCodes maps "country|English subdivision name" (DB-IP City Lite spellings, plus the
// Natural Earth / ISO names) to the ISO 3166-2 suffix.
var subdivisionCodes = map[string]string{
	// Germany
	"DE|Baden-Württemberg": "BW", "DE|Baden-Wurttemberg": "BW",
	"DE|Bavaria": "BY",
	"DE|Berlin":  "BE", "DE|State of Berlin": "BE",
	"DE|Brandenburg": "BB",
	"DE|Bremen":      "HB", "DE|City state Bremen": "HB", "DE|Free Hanseatic City of Bremen": "HB",
	"DE|Hamburg": "HH", "DE|Free and Hanseatic City of Hamburg": "HH",
	"DE|Hesse":                  "HE",
	"DE|Lower Saxony":           "NI",
	"DE|Mecklenburg-Vorpommern": "MV", "DE|Mecklenburg-Western Pomerania": "MV",
	"DE|North Rhine-Westphalia": "NW",
	"DE|Rhineland-Palatinate":   "RP", "DE|Rheinland-Pfalz": "RP",
	"DE|Saarland":           "SL",
	"DE|Saxony":             "SN",
	"DE|Saxony-Anhalt":      "ST",
	"DE|Schleswig-Holstein": "SH",
	"DE|Thuringia":          "TH",
	// Austria
	"AT|Burgenland":    "1",
	"AT|Carinthia":     "2",
	"AT|Lower Austria": "3",
	"AT|Upper Austria": "4",
	"AT|Salzburg":      "5", "AT|State of Salzburg": "5",
	"AT|Styria":     "6",
	"AT|Tyrol":      "7",
	"AT|Vorarlberg": "8",
	"AT|Vienna":     "9", "AT|State of Vienna": "9",
	// Switzerland
	"CH|Aargau":                 "AG",
	"CH|Appenzell Ausserrhoden": "AR",
	"CH|Appenzell Innerrhoden":  "AI",
	"CH|Basel-City":             "BS", "CH|Basel-Stadt": "BS",
	"CH|Basel-Landschaft": "BL",
	"CH|Bern":             "BE",
	"CH|Fribourg":         "FR",
	"CH|Geneva":           "GE",
	"CH|Glarus":           "GL",
	"CH|Grisons":          "GR", "CH|Graubünden": "GR",
	"CH|Jura":       "JU",
	"CH|Lucerne":    "LU",
	"CH|Neuchâtel":  "NE",
	"CH|Nidwalden":  "NW",
	"CH|Obwalden":   "OW",
	"CH|Saint Gall": "SG", "CH|St. Gallen": "SG",
	"CH|Schaffhausen": "SH",
	"CH|Schwyz":       "SZ",
	"CH|Solothurn":    "SO",
	"CH|Thurgau":      "TG",
	"CH|Ticino":       "TI",
	"CH|Uri":          "UR",
	"CH|Valais":       "VS",
	"CH|Vaud":         "VD",
	"CH|Zug":          "ZG",
	"CH|Zurich":       "ZH", "CH|Zürich": "ZH",
	// United States
	"US|Alabama": "AL", "US|Alaska": "AK", "US|Arizona": "AZ", "US|Arkansas": "AR",
	"US|California": "CA", "US|Colorado": "CO", "US|Connecticut": "CT", "US|Delaware": "DE",
	"US|District of Columbia": "DC", "US|Florida": "FL", "US|Georgia": "GA", "US|Hawaii": "HI",
	"US|Idaho": "ID", "US|Illinois": "IL", "US|Indiana": "IN", "US|Iowa": "IA",
	"US|Kansas": "KS", "US|Kentucky": "KY", "US|Louisiana": "LA", "US|Maine": "ME",
	"US|Maryland": "MD", "US|Massachusetts": "MA", "US|Michigan": "MI", "US|Minnesota": "MN",
	"US|Mississippi": "MS", "US|Missouri": "MO", "US|Montana": "MT", "US|Nebraska": "NE",
	"US|Nevada": "NV", "US|New Hampshire": "NH", "US|New Jersey": "NJ", "US|New Mexico": "NM",
	"US|New York": "NY", "US|North Carolina": "NC", "US|North Dakota": "ND", "US|Ohio": "OH",
	"US|Oklahoma": "OK", "US|Oregon": "OR", "US|Pennsylvania": "PA", "US|Rhode Island": "RI",
	"US|South Carolina": "SC", "US|South Dakota": "SD", "US|Tennessee": "TN", "US|Texas": "TX",
	"US|Utah": "UT", "US|Vermont": "VT", "US|Virginia": "VA", "US|Washington": "WA",
	"US|West Virginia": "WV", "US|Wisconsin": "WI", "US|Wyoming": "WY",
}
