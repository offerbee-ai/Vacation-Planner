// Package placesnew is a thin client for Google Places API (New).
//
// It covers only what the geo service uses: Nearby Search (New). It has no
// dependency on the rest of the module, mirroring the applemaps package.
package placesnew

// LatLng is a WGS84 coordinate.
type LatLng struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// SearchNearbyRequest is one places:searchNearby call.
type SearchNearbyRequest struct {
	// IncludedTypes filters results to places carrying any of these types
	// (Google's Table A).
	IncludedTypes []string
	// Center and RadiusMeters form the circle results are restricted to.
	Center LatLng
	// RadiusMeters must be in (0, 50000].
	RadiusMeters float64
	// MaxResultCount must be in 1..20. The API has no pagination.
	MaxResultCount int
	// RankPreference is "POPULARITY" or "DISTANCE". Empty leaves Google's default.
	RankPreference string
	// LanguageCode is the BCP 47 language of the response. Empty leaves Google's default.
	LanguageCode string
	// FieldMask is required. Each entry is a response path such as "places.id".
	// The request bills at the highest SKU tier of any field listed.
	FieldMask []string
}

// LocalizedText is a string with the language it is written in.
type LocalizedText struct {
	Text         string `json:"text"`
	LanguageCode string `json:"languageCode"`
}

// OpeningHours carries the human-readable weekly hours of a place.
type OpeningHours struct {
	// WeekdayDescriptions has one entry per day, e.g. "Monday: 9:00 AM – 5:00 PM".
	// Google documents that the first day depends on the locale.
	WeekdayDescriptions []string `json:"weekdayDescriptions"`
}

// Place is the subset of a Places API (New) place this module reads.
type Place struct {
	ID               string        `json:"id"`
	DisplayName      LocalizedText `json:"displayName"`
	Location         LatLng        `json:"location"`
	Types            []string      `json:"types"`
	PrimaryType      string        `json:"primaryType"`
	BusinessStatus   string        `json:"businessStatus"`
	FormattedAddress string        `json:"formattedAddress"`
	AdrFormatAddress string        `json:"adrFormatAddress"`
	GoogleMapsURI    string        `json:"googleMapsUri"`
	Rating           float32       `json:"rating"`
	UserRatingCount  int           `json:"userRatingCount"`
	// PriceLevel is an enum string such as "PRICE_LEVEL_MODERATE"; empty when unknown.
	PriceLevel          string        `json:"priceLevel"`
	RegularOpeningHours *OpeningHours `json:"regularOpeningHours"`
}

// searchNearbyBody is the JSON body of places:searchNearby.
type searchNearbyBody struct {
	IncludedTypes       []string            `json:"includedTypes,omitempty"`
	MaxResultCount      int                 `json:"maxResultCount"`
	RankPreference      string              `json:"rankPreference,omitempty"`
	LanguageCode        string              `json:"languageCode,omitempty"`
	LocationRestriction locationRestriction `json:"locationRestriction"`
}

type locationRestriction struct {
	Circle circle `json:"circle"`
}

type circle struct {
	Center LatLng  `json:"center"`
	Radius float64 `json:"radius"`
}

// searchNearbyResponse is the success body. An absent places key means no results.
type searchNearbyResponse struct {
	Places []Place `json:"places"`
}
