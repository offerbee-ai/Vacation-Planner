package iowrappers

import (
	"context"

	"github.com/weihesdlegend/Vacation-planner/POI"
	"github.com/weihesdlegend/Vacation-planner/placesnew"
)

// categorySearcher is the Places API (New) side of the router; *PlacesNewClient
// satisfies it.
type categorySearcher interface {
	NearbySearch(context.Context, *PlaceSearchRequest) ([]POI.Place, error)
}

// PlacesNewRouter sends category searches to Places API (New) and everything else
// to next.
//
// Keyword (brand) searches stay on next because Nearby Search (New) has no keyword
// parameter. So do eatery searches at price level 3 or 4, which the legacy request
// narrows with MinPrice and MaxPrice: the new API has no price filter. So do
// searches asking for more places than the new API can return without paging
// (placesNewCapacity). Any error from the new API falls back to next for that
// search, so a revoked key or a disabled API costs the saving, not the feature.
type PlacesNewRouter struct {
	next      SearchClient
	placesNew categorySearcher
}

func NewPlacesNewRouter(next SearchClient, placesNew categorySearcher) *PlacesNewRouter {
	return &PlacesNewRouter{next: next, placesNew: placesNew}
}

func (r *PlacesNewRouter) NearbySearch(ctx context.Context, request *PlaceSearchRequest) ([]POI.Place, error) {
	if request.Keyword != "" {
		return r.next.NearbySearch(ctx, request)
	}
	if POI.PriceyEatery(request.PlaceCat, request.PriceLevel) {
		// The trip planner keeps only places at exactly this price level. Unfiltered,
		// the new API's 20 most popular results per type would mostly be discarded.
		return r.next.NearbySearch(ctx, request)
	}

	if request.MinNumResults > placesNewCapacity(request.PlaceCat) {
		// Nearby Search (New) cannot page. The legacy client keeps paging until the
		// caller's minimum is met, so a request for more than one new-API search can
		// return stays there: answered short, the cell would be stamped fresh and the
		// places beyond the first page hidden for the refresh window.
		return r.next.NearbySearch(ctx, request)
	}

	places, err := r.placesNew.NearbySearch(ctx, request)
	if err != nil {
		// A fallback costs the failed attempt plus a legacy search with its Place
		// Details calls, so a silent one would hide real spend.
		Logger.Warnw("placesnew: falling back to legacy", "category", request.PlaceCat, "error", err)
		return r.next.NearbySearch(ctx, request)
	}
	// An empty result is an answer, not a failure: nothing of this category is in
	// range. Falling back would buy the same answer twice.
	return places, nil
}

// placesNewCapacity is the most places one Places API (New) category search can
// return: a full page for each of the category's searched types.
func placesNewCapacity(category POI.PlaceCategory) uint {
	return uint(len(POI.GetPlaceTypes(category)) * placesNewMaxResultCount)
}

func (r *PlacesNewRouter) Geocode(ctx context.Context, query *GeocodeQuery) (float64, float64, error) {
	return r.next.Geocode(ctx, query)
}

func (r *PlacesNewRouter) ReverseGeocode(ctx context.Context, latitude, longitude float64) (*GeocodeQuery, error) {
	return r.next.ReverseGeocode(ctx, latitude, longitude)
}

// PlacesNewSettings is the deployment-time configuration for Places API (New).
type PlacesNewSettings struct {
	// Enabled is false by default: with it off no Places API (New) code path runs.
	Enabled bool
	// APIKey is a key with Places API (New) enabled. Empty means reuse the legacy
	// Maps key, which works when that key's API restrictions include it.
	APIKey string
}

// EnablePlacesNew routes category nearby searches through Places API (New),
// keeping the current searcher for brand searches, geocoding and as the fallback.
// It is a no-op when settings.Enabled is false.
//
// Call it before EnableAppleMaps so the Apple router wraps this one: Apple then
// keeps geocoding, and NearbySearch passes through it to here.
//
// It returns an error rather than logging and continuing so the caller can
// decide; the caller in planner.Init deliberately continues on the legacy API.
func (s *PoiSearcher) EnablePlacesNew(settings PlacesNewSettings) error {
	if !settings.Enabled {
		return nil
	}

	apiKey := settings.APIKey
	if apiKey == "" && s.mapsClient != nil {
		apiKey = s.mapsClient.apiKey
	}
	client, err := placesnew.New(placesnew.Options{APIKey: apiKey})
	if err != nil {
		return err
	}

	s.searcher = NewPlacesNewRouter(s.searcher, NewPlacesNewClient(client))
	// Places API (New) results lack the photo and summary an earlier search stored,
	// so from here on a cold search's write fills those gaps instead of blanking them.
	s.mergeOnWrite = true
	Logger.Infow("placesnew: category search enabled", "dedicatedKey", settings.APIKey != "")
	return nil
}
