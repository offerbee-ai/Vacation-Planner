package iowrappers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/weihesdlegend/Vacation-planner/POI"
	"github.com/weihesdlegend/Vacation-planner/placesnew"
)

const (
	// placesNewMaxResultCount is the most places one Nearby Search (New) returns.
	// The API has no pagination, so this is also the coverage per searched type —
	// the same as the single legacy page of 20 a cold search reads today.
	placesNewMaxResultCount = 20

	// placesNewMaxRadiusMeters is the API's upper bound on the search circle.
	placesNewMaxRadiusMeters = 50000

	// placesNewConcurrency bounds in-flight Nearby Search (New) calls, matching the
	// legacy client's API semaphore.
	placesNewConcurrency = 5

	// PlacesNewSearchTimeout bounds one category search on the new API.
	//
	// It is deliberately much shorter than GoogleMapsSearchTimeout. A failed
	// attempt is followed by a full legacy search, and OfferBee abandons a geo
	// request after 15 seconds: at the legacy 10 seconds a hung Places API (New)
	// would use up the caller's budget before the fallback could finish, so nothing
	// would be cached and every request would wait again. A healthy search is a
	// handful of sub-second calls, five at a time.
	// TestPlacesNewSearchTimeoutLeavesRoomForLegacyFallback pins the sum.
	PlacesNewSearchTimeout = 4 * time.Second

	// A place the API returns with no business status is served only when its
	// reviews say it is worth showing: at least this rating from at least this many
	// reviewers. See businessStatusForPlacesNew.
	placesNewStatuslessMinRating      = 4.0
	placesNewStatuslessMinRatingCount = 50

	placesNewRankPreference = "POPULARITY"
	placesNewLanguageCode   = "en"
)

// PlacesNewNearbyFieldMask is what every category search requests.
//
// A request bills at the highest SKU tier of any field listed. Everything here is
// Pro or Enterprise tier; TestPlacesNewNearbyFieldMaskStaysOffAtmosphereTier bans
// the Enterprise + Atmosphere fields and photos.
var PlacesNewNearbyFieldMask = []string{
	"places.id", "places.displayName", "places.location", "places.types",
	"places.primaryType", "places.businessStatus", "places.formattedAddress",
	"places.adrFormatAddress", "places.googleMapsUri", "places.rating",
	"places.userRatingCount", "places.priceLevel", "places.regularOpeningHours",
}

// placesNewAPI is the one method the adapter needs; *placesnew.Client satisfies it.
type placesNewAPI interface {
	SearchNearby(context.Context, placesnew.SearchNearbyRequest) ([]placesnew.Place, error)
}

// PlacesNewClient serves category nearby searches from Places API (New) and
// returns them as POI.Place values in the service's legacy type vocabulary.
//
// Unlike the legacy client it needs no Place Details pass: hours, address and the
// Maps URL arrive in the search response.
type PlacesNewClient struct {
	api          placesNewAPI
	sem          chan struct{}
	cachedPlaces CachedPlaceLookup
	timeout      time.Duration
}

// NewPlacesNewClient returns an adapter over api. lookup resolves already-stored
// records so fields the response lacks are not blanked by the cache's blind
// upsert; nil disables that.
func NewPlacesNewClient(api placesNewAPI, lookup CachedPlaceLookup) *PlacesNewClient {
	return &PlacesNewClient{
		api:          api,
		sem:          make(chan struct{}, placesNewConcurrency),
		cachedPlaces: lookup,
		timeout:      PlacesNewSearchTimeout,
	}
}

// NearbySearch serves a category request (request.Keyword == "").
//
// It issues one request per searched type of the category. If any of them fails
// the whole search fails and no places are returned: the caller stamps a
// successful search fresh for MinMapsResultRefreshDuration, so a partial result
// must not look like a complete one.
func (c *PlacesNewClient) NearbySearch(ctx context.Context, request *PlaceSearchRequest) ([]POI.Place, error) {
	if request.Keyword != "" {
		return nil, errors.New("placesnew: keyword searches are not supported by Nearby Search (New)")
	}
	placeTypes := POI.GetPlaceTypes(request.PlaceCat)
	if len(placeTypes) == 0 {
		return nil, fmt.Errorf("placesnew: category %q has no searched place types", request.PlaceCat)
	}

	startTime := time.Now()
	// The budget covers the API calls only. The cache lookup further down runs on the
	// caller's context: a search that succeeds at the edge of its budget must still
	// gap-fill, or the caller's upsert blanks the stored fields.
	searchCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	type fetchResult struct {
		places []placesnew.Place
		err    error
	}
	// Each goroutine writes only its own slot, so no further synchronization is needed.
	fetched := make([]fetchResult, len(placeTypes))
	var wg sync.WaitGroup
	for i, placeType := range placeTypes {
		wg.Add(1)
		go func(i int, placeType POI.LocationType) {
			defer wg.Done()
			select {
			case c.sem <- struct{}{}:
				defer func() { <-c.sem }()
			case <-searchCtx.Done():
				fetched[i].err = searchCtx.Err()
				return
			}
			fetched[i].places, fetched[i].err = c.api.SearchNearby(searchCtx, c.searchRequest(request, placeType))
		}(i, placeType)
	}
	wg.Wait()

	for i, placeType := range placeTypes {
		if fetched[i].err != nil {
			return nil, fmt.Errorf("placesnew: nearby search for place type %s: %w", placeType, fetched[i].err)
		}
	}

	// Parse in GetPlaceTypes order so the output order and the cross-type dedup are
	// deterministic regardless of which request finished first.
	places := make([]POI.Place, 0)
	seen := make(map[string]bool)
	unresolved := make(map[string]int)
	for i := range placeTypes {
		for _, result := range fetched[i].places {
			if seen[result.ID] {
				continue
			}
			seen[result.ID] = true

			// Parity with parsePlacesSearchResponse: places nobody has rated are dropped.
			if result.UserRatingCount == 0 {
				continue
			}
			locationType := POI.ResolveLegacyLocationType(result.PrimaryType, result.Types)
			if locationType == POI.LocationTypeAny {
				// Nothing in the legacy vocabulary describes this place, so it has no
				// category bucket to live in.
				unresolved[result.PrimaryType]++
				continue
			}
			places = append(places, placeFromPlacesNew(result, locationType))
		}
	}

	restoreCachedDetails(places, c.lookupCachedPlaces(ctx, places))

	Logger.Infof("placesnew: nearby search category=%s requests=%d places=%d unresolved=%d unresolvedPrimaryTypes=%v duration=%s",
		request.PlaceCat, len(placeTypes), len(places), countValues(unresolved), unresolved, time.Since(startTime))
	return places, nil
}

func (c *PlacesNewClient) searchRequest(request *PlaceSearchRequest, placeType POI.LocationType) placesnew.SearchNearbyRequest {
	return placesnew.SearchNearbyRequest{
		IncludedTypes: []string{string(placeType)},
		Center: placesnew.LatLng{
			Latitude:  request.Location.Latitude,
			Longitude: request.Location.Longitude,
		},
		RadiusMeters:   float64(min(request.Radius, placesNewMaxRadiusMeters)),
		MaxResultCount: placesNewMaxResultCount,
		RankPreference: placesNewRankPreference,
		LanguageCode:   placesNewLanguageCode,
		FieldMask:      PlacesNewNearbyFieldMask,
	}
}

// lookupCachedPlaces resolves the stored records for the parsed places in one round
// trip. A nil lookup or a failed one returns nil: the search still succeeds, it
// just cannot gap-fill from the cache.
func (c *PlacesNewClient) lookupCachedPlaces(ctx context.Context, places []POI.Place) map[string]POI.Place {
	if c.cachedPlaces == nil || len(places) == 0 {
		return nil
	}
	placeIDs := make([]string, 0, len(places))
	for _, place := range places {
		placeIDs = append(placeIDs, place.ID)
	}
	cached, err := c.cachedPlaces(ctx, placeIDs)
	if err != nil {
		Logger.Debugf("placesnew: cached place lookup failed, skipping gap-fill: %v", err)
		return nil
	}
	return cached
}

// placeFromPlacesNew converts one API result. locationType is the place's own
// resolved type, not the type the search asked for: the cache files a place under
// its LocationType's category, so a supermarket a restaurant search happens to
// return lands in the Shopping bucket.
func placeFromPlacesNew(result placesnew.Place, locationType POI.LocationType) POI.Place {
	var openingHours *POI.OpeningHours
	if result.RegularOpeningHours != nil {
		if hours, ok := mondayFirstHours(result.RegularOpeningHours.WeekdayDescriptions); ok {
			openingHours = hours
		}
	}

	place := POI.CreatePlace(
		result.DisplayName.Text,
		result.AdrFormatAddress,
		result.FormattedAddress,
		businessStatusForPlacesNew(result),
		locationType,
		openingHours,
		result.ID,
		priceLevelFromEnum(result.PriceLevel),
		result.Rating,
		result.GoogleMapsURI,
		nil, // no photo: the field mask requests none
		result.UserRatingCount,
		result.Location.Latitude,
		result.Location.Longitude,
		nil, // no summary: editorialSummary is an Atmosphere-tier field
	)

	// The resolved type goes first so POI.PrimaryLocationType(place.Types), and with
	// it ReclassifyForCategory, sees a legacy-vocabulary type. Google documents the
	// new API's types as an unordered set, so its own first entry means nothing.
	types := make([]string, 0, len(result.Types)+1)
	types = append(types, string(locationType))
	for _, placeType := range result.Types {
		if placeType != string(locationType) {
			types = append(types, placeType)
		}
	}
	place.Types = types
	return place
}

// businessStatusForPlacesNew returns the status to store for one API result.
//
// Only OPERATIONAL places are served (PoiSearcher and the cache read both filter
// on it), and a status Google reports is always kept as is: a closed place stays
// hidden however well reviewed it is. The one case decided here is a place with no
// status at all. Hiding every such place would drop open businesses, so one that
// is both well rated and widely reviewed is treated as open; the rest keep their
// missing status and stay hidden.
func businessStatusForPlacesNew(result placesnew.Place) string {
	switch result.BusinessStatus {
	case "", "BUSINESS_STATUS_UNSPECIFIED":
		if result.Rating >= placesNewStatuslessMinRating &&
			result.UserRatingCount >= placesNewStatuslessMinRatingCount {
			return string(POI.Operational)
		}
	}
	return result.BusinessStatus
}

var weekdayDescriptionPrefixes = [7]string{
	"Monday:", "Tuesday:", "Wednesday:", "Thursday:", "Friday:", "Saturday:", "Sunday:",
}

// mondayFirstHours returns the 7 descriptions ordered Monday..Sunday, or ok=false.
//
// Google documents that the first day of weekdayDescriptions depends on the
// locale, so the order is taken from each entry's day name rather than its
// position. Anything unexpected — not 7 entries, a day missing or repeated, names
// not in English — is reported as not ok, and the caller treats the place as having
// no hours: hours stored one day off would make KnownClosedOnDay hide open places.
func mondayFirstHours(descs []string) (*POI.OpeningHours, bool) {
	if len(descs) != len(weekdayDescriptionPrefixes) {
		return nil, false
	}
	ordered := make([]string, len(weekdayDescriptionPrefixes))
	var seen [len(weekdayDescriptionPrefixes)]bool
	for _, desc := range descs {
		day := -1
		for i, prefix := range weekdayDescriptionPrefixes {
			if strings.HasPrefix(desc, prefix) {
				day = i
				break
			}
		}
		if day < 0 || seen[day] {
			return nil, false
		}
		seen[day] = true
		ordered[day] = desc
	}
	return &POI.OpeningHours{Hours: ordered}, true
}

// priceLevelFromEnum maps the new API's price enum to the legacy 0–4 int. The
// legacy API reports a missing price as 0, so unknown, unspecified and free all
// map to 0 and the wire value keeps its meaning.
func priceLevelFromEnum(level string) int {
	switch level {
	case "PRICE_LEVEL_INEXPENSIVE":
		return POI.PriceLevelOne
	case "PRICE_LEVEL_MODERATE":
		return POI.PriceLevelTwo
	case "PRICE_LEVEL_EXPENSIVE":
		return POI.PriceLevelThree
	case "PRICE_LEVEL_VERY_EXPENSIVE":
		return POI.PriceLevelFour
	default:
		return POI.PriceLevelZero
	}
}

func countValues(counts map[string]int) int {
	total := 0
	for _, count := range counts {
		total += count
	}
	return total
}
