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
	// The API has no pagination, so this is also the coverage per request, shared by
	// every type in the request's group (POI.GetPlaceTypeGroups).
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

// ErrPlacesNewNeedsPaging reports a search the API answered but only paging could
// complete: it returned fewer results than the request's minimum, and at least one
// group of searched types returned a full page, so more of those types exist.
//
// Nearby Search (New) cannot page and the legacy client can, so the router hands
// such a search to legacy. Returning the short answer instead would have the
// caller stamp it fresh and hide the remaining places for the refresh window. The
// room left in other groups' pages does not help: each request has its own limit.
//
// Results are counted the way the legacy client counts them when it decides
// whether to fetch another page: every result returned, before deduplication and
// before closed, unrated or off-category places are dropped. Counting only what
// can be served would hand over searches legacy would not page either, and buy
// the same page twice.
//
// A short answer with no full page is not this error. The API then returned
// everything in range, and paging would find nothing more.
var ErrPlacesNewNeedsPaging = errors.New("more places exist than Nearby Search (New) returns without paging")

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
	api     placesNewAPI
	sem     chan struct{}
	timeout time.Duration
}

// NewPlacesNewClient returns an adapter over api.
//
// Its results lack fields an earlier search may have stored (photo, summary,
// sometimes hours). The adapter does not look those up: the caller must persist
// with RedisClient.MergePlacesAddGeoLocations, which fills the gaps and writes in
// one transaction. PoiSearcher.EnablePlacesNew arranges that.
func NewPlacesNewClient(api placesNewAPI) *PlacesNewClient {
	return &PlacesNewClient{
		api:     api,
		sem:     make(chan struct{}, placesNewConcurrency),
		timeout: PlacesNewSearchTimeout,
	}
}

// NearbySearch serves a category request (request.Keyword == "").
//
// It issues one request per group of searched types (POI.GetPlaceTypeGroups), since
// Google bills each request however many types it names. If any of them fails
// the whole search fails and no places are returned: the caller stamps a
// successful search fresh for MinMapsResultRefreshDuration, so a partial result
// must not look like a complete one. For the same reason it returns
// ErrPlacesNewNeedsPaging rather than an answer only paging could complete.
func (c *PlacesNewClient) NearbySearch(ctx context.Context, request *PlaceSearchRequest) ([]POI.Place, error) {
	if request.Keyword != "" {
		return nil, errors.New("placesnew: keyword searches are not supported by Nearby Search (New)")
	}
	typeGroups := POI.GetPlaceTypeGroups(request.PlaceCat)
	if len(typeGroups) == 0 {
		return nil, fmt.Errorf("placesnew: category %q has no searched place types", request.PlaceCat)
	}

	startTime := time.Now()
	searchCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	type fetchResult struct {
		places []placesnew.Place
		err    error
	}
	// Each goroutine writes only its own slot, so no further synchronization is needed.
	fetched := make([]fetchResult, len(typeGroups))
	var wg sync.WaitGroup
	for i, typeGroup := range typeGroups {
		wg.Add(1)
		go func(i int, typeGroup []POI.LocationType) {
			defer wg.Done()
			select {
			case c.sem <- struct{}{}:
				defer func() { <-c.sem }()
			case <-searchCtx.Done():
				fetched[i].err = searchCtx.Err()
				return
			}
			fetched[i].places, fetched[i].err = c.api.SearchNearby(searchCtx, c.searchRequest(request, typeGroup))
		}(i, typeGroup)
	}
	wg.Wait()

	for i, typeGroup := range typeGroups {
		if fetched[i].err != nil {
			return nil, fmt.Errorf("placesnew: nearby search for place types %v: %w", typeGroup, fetched[i].err)
		}
	}

	// Parse in group order so the output order and the cross-group dedup are
	// deterministic regardless of which request finished first.
	places := make([]POI.Place, 0)
	seen := make(map[string]bool)
	unresolved := make(map[string]int)
	var fullPageGroups [][]POI.LocationType
	returned := 0
	for i := range typeGroups {
		returned += len(fetched[i].places)
		if len(fetched[i].places) >= placesNewMaxResultCount {
			fullPageGroups = append(fullPageGroups, typeGroups[i])
		}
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

	if uint(returned) < request.MinNumResults && len(fullPageGroups) > 0 {
		return nil, fmt.Errorf("placesnew: category %s returned %d results of the %d asked for and place types %v returned a full page: %w",
			request.PlaceCat, returned, request.MinNumResults, fullPageGroups, ErrPlacesNewNeedsPaging)
	}

	Logger.Infof("placesnew: nearby search category=%s requests=%d places=%d unresolved=%d unresolvedPrimaryTypes=%v duration=%s",
		request.PlaceCat, len(typeGroups), len(places), countValues(unresolved), unresolved, time.Since(startTime))
	return places, nil
}

func (c *PlacesNewClient) searchRequest(request *PlaceSearchRequest, typeGroup []POI.LocationType) placesnew.SearchNearbyRequest {
	includedTypes := make([]string, len(typeGroup))
	for i, placeType := range typeGroup {
		includedTypes[i] = string(placeType)
	}
	return placesnew.SearchNearbyRequest{
		IncludedTypes: includedTypes,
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
