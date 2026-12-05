package iowrappers

import (
	"context"
	"errors"
	"testing"

	"github.com/weihesdlegend/Vacation-planner/POI"
)

// stubCategorySearcher stands in for the Places API (New) adapter.
type stubCategorySearcher struct {
	calls  int
	places []POI.Place
	err    error
}

func (s *stubCategorySearcher) NearbySearch(context.Context, *PlaceSearchRequest) ([]POI.Place, error) {
	s.calls++
	return s.places, s.err
}

func categoryRequest() *PlaceSearchRequest {
	return &PlaceSearchRequest{PlaceCat: POI.PlaceCategoryEatery, Radius: 8000}
}

func TestPlacesNewRouterSendsCategorySearchToNewClient(t *testing.T) {
	_ = CreateLogger()
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{places: []POI.Place{{ID: "a"}, {ID: "b"}}}
	router := NewPlacesNewRouter(legacy, placesNew)

	places, err := router.NearbySearch(context.Background(), categoryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 2 {
		t.Errorf("len(places) = %d, want 2", len(places))
	}
	if placesNew.calls != 1 {
		t.Errorf("new client calls = %d, want 1", placesNew.calls)
	}
	if legacy.nearbySearchCalls != 0 {
		t.Errorf("legacy NearbySearch calls = %d, want 0", legacy.nearbySearchCalls)
	}
}

func TestPlacesNewRouterKeepsKeywordSearchOnLegacy(t *testing.T) {
	_ = CreateLogger()
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{}
	router := NewPlacesNewRouter(legacy, placesNew)
	request := categoryRequest()
	request.Keyword = "Starbucks"

	if _, err := router.NearbySearch(context.Background(), request); err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if placesNew.calls != 0 {
		t.Errorf("new client calls = %d, want 0: Nearby Search (New) has no keyword", placesNew.calls)
	}
	if legacy.nearbySearchCalls != 1 {
		t.Errorf("legacy NearbySearch calls = %d, want 1", legacy.nearbySearchCalls)
	}
}

// The legacy request pins MinPrice and MaxPrice for an eatery search at price
// level 3 or 4, and the trip planner then keeps only places at that exact level.
// Nearby Search (New) has no price filter: its 20 most popular results per type
// would mostly be filtered away, leaving the planner no candidates where expensive
// restaurants exist.
func TestPlacesNewRouterKeepsPriceyEaterySearchOnLegacy(t *testing.T) {
	_ = CreateLogger()
	for _, priceLevel := range []POI.PriceLevel{POI.PriceLevelThree, POI.PriceLevelFour} {
		legacy := &stubSearchClient{}
		placesNew := &stubCategorySearcher{}
		router := NewPlacesNewRouter(legacy, placesNew)
		request := categoryRequest()
		request.PriceLevel = priceLevel

		if _, err := router.NearbySearch(context.Background(), request); err != nil {
			t.Fatalf("price level %d: NearbySearch: %v", priceLevel, err)
		}
		if placesNew.calls != 0 {
			t.Errorf("price level %d: new client calls = %d, want 0", priceLevel, placesNew.calls)
		}
		if legacy.nearbySearchCalls != 1 {
			t.Errorf("price level %d: legacy NearbySearch calls = %d, want 1", priceLevel, legacy.nearbySearchCalls)
		}
	}
}

// Price only narrows eatery searches, and only from level 3 up, so everything
// else still moves to the new API whatever price level the request carries.
func TestPlacesNewRouterSendsUnfilteredPriceLevelsToNewClient(t *testing.T) {
	_ = CreateLogger()
	requests := map[string]*PlaceSearchRequest{
		"eatery at level 2":  {PlaceCat: POI.PlaceCategoryEatery, PriceLevel: POI.PriceLevelTwo},
		"lodging at level 4": {PlaceCat: POI.PlaceCategoryLodging, PriceLevel: POI.PriceLevelFour},
	}
	for name, request := range requests {
		legacy := &stubSearchClient{}
		placesNew := &stubCategorySearcher{}
		router := NewPlacesNewRouter(legacy, placesNew)

		if _, err := router.NearbySearch(context.Background(), request); err != nil {
			t.Fatalf("%s: NearbySearch: %v", name, err)
		}
		if placesNew.calls != 1 || legacy.nearbySearchCalls != 0 {
			t.Errorf("%s: %d new client calls and %d legacy calls, want 1 and 0",
				name, placesNew.calls, legacy.nearbySearchCalls)
		}
	}
}

func TestPlacesNewRouterFallsBackToLegacyOnError(t *testing.T) {
	_ = CreateLogger()
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{err: errors.New("PERMISSION_DENIED")}
	router := NewPlacesNewRouter(legacy, placesNew)

	if _, err := router.NearbySearch(context.Background(), categoryRequest()); err != nil {
		t.Errorf("NearbySearch err = %v, want nil after the legacy fallback", err)
	}
	if placesNew.calls != 1 {
		t.Errorf("new client calls = %d, want 1", placesNew.calls)
	}
	if legacy.nearbySearchCalls != 1 {
		t.Errorf("legacy NearbySearch calls = %d, want 1", legacy.nearbySearchCalls)
	}
}

func TestPlacesNewRouterDoesNotFallBackOnEmptyResult(t *testing.T) {
	_ = CreateLogger()
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{}
	router := NewPlacesNewRouter(legacy, placesNew)

	places, err := router.NearbySearch(context.Background(), categoryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 0 {
		t.Errorf("len(places) = %d, want 0", len(places))
	}
	if legacy.nearbySearchCalls != 0 {
		t.Errorf("legacy NearbySearch calls = %d, want 0: an empty answer is an answer", legacy.nearbySearchCalls)
	}
}

func TestPlacesNewRouterDelegatesGeocoding(t *testing.T) {
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{}
	router := NewPlacesNewRouter(legacy, placesNew)

	if _, _, err := router.Geocode(context.Background(), &GeocodeQuery{City: "x"}); err != nil {
		t.Fatalf("Geocode: %v", err)
	}
	if _, err := router.ReverseGeocode(context.Background(), 1, 2); err != nil {
		t.Fatalf("ReverseGeocode: %v", err)
	}
	if legacy.geocodeCalls != 1 || legacy.reverseGeocodeCalls != 1 {
		t.Errorf("got %d geocode and %d reverse calls on legacy, want 1 and 1",
			legacy.geocodeCalls, legacy.reverseGeocodeCalls)
	}
	if placesNew.calls != 0 {
		t.Errorf("new client calls = %d, want 0", placesNew.calls)
	}
}

func TestEnablePlacesNewDisabledLeavesSearcherUntouched(t *testing.T) {
	stub := &stubSearchClient{}
	s := &PoiSearcher{searcher: stub}

	if err := s.EnablePlacesNew(PlacesNewSettings{}); err != nil {
		t.Fatalf("EnablePlacesNew: %v", err)
	}
	if s.searcher != SearchClient(stub) {
		t.Error("a disabled EnablePlacesNew replaced the searcher")
	}
	if s.mergeOnWrite {
		t.Error("a disabled EnablePlacesNew changed how cold searches are written")
	}
}

func TestEnablePlacesNewInstallsRouterOverExistingSearcher(t *testing.T) {
	_ = CreateLogger()
	stub := &stubSearchClient{}
	s := &PoiSearcher{searcher: stub, mapsClient: &MapsClient{}, redisClient: &RedisClient{}}

	if err := s.EnablePlacesNew(PlacesNewSettings{Enabled: true, APIKey: "k"}); err != nil {
		t.Fatalf("EnablePlacesNew: %v", err)
	}
	router, ok := s.searcher.(*PlacesNewRouter)
	if !ok {
		t.Fatalf("searcher = %T, want *PlacesNewRouter", s.searcher)
	}
	// Keyword searches must still reach the searcher that was there before.
	request := categoryRequest()
	request.Keyword = "Starbucks"
	if _, err := router.NearbySearch(context.Background(), request); err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if stub.nearbySearchCalls != 1 {
		t.Errorf("previous searcher NearbySearch calls = %d, want 1", stub.nearbySearchCalls)
	}
}

func TestEnablePlacesNewWithoutAnyKeyFailsAndLeavesSearcherUntouched(t *testing.T) {
	stub := &stubSearchClient{}
	s := &PoiSearcher{searcher: stub, mapsClient: &MapsClient{}, redisClient: &RedisClient{}}

	if err := s.EnablePlacesNew(PlacesNewSettings{Enabled: true}); err == nil {
		t.Error("err = nil, want an error when neither key is set")
	}
	if s.searcher != SearchClient(stub) {
		t.Error("a failed EnablePlacesNew replaced the searcher")
	}
	if s.mergeOnWrite {
		t.Error("a failed EnablePlacesNew changed how cold searches are written")
	}
}

func TestPlacesNewRouterComposesUnderAppleRouter(t *testing.T) {
	_ = CreateLogger()
	apple := &stubSearchClient{}
	legacy := &stubSearchClient{}
	placesNew := &stubCategorySearcher{places: []POI.Place{{ID: "a"}}}
	router := NewAppleGeocodeRouter(apple, NewPlacesNewRouter(legacy, placesNew), nil)

	places, err := router.NearbySearch(context.Background(), categoryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 1 || placesNew.calls != 1 {
		t.Errorf("category search: %d places, %d new client calls, want 1 and 1", len(places), placesNew.calls)
	}
	if legacy.nearbySearchCalls != 0 {
		t.Errorf("legacy NearbySearch calls = %d, want 0", legacy.nearbySearchCalls)
	}

	if _, _, err := router.Geocode(context.Background(), &GeocodeQuery{City: "x"}); err != nil {
		t.Fatalf("Geocode: %v", err)
	}
	if apple.geocodeCalls != 1 {
		t.Errorf("apple geocode calls = %d, want 1", apple.geocodeCalls)
	}
	if legacy.geocodeCalls != 0 {
		t.Errorf("legacy geocode calls = %d, want 0", legacy.geocodeCalls)
	}
}

// Nearby Search (New) has no pagination: it returns at most 20 places per
// searched type, so a category with one searched type (Lodging) tops out at 20.
// The legacy client pages until the caller's minimum is met. A request for more
// than the new API can return stays on legacy; answered short, the cell would be
// stamped fresh and the places beyond the first 20 hidden for the refresh window.
func TestPlacesNewRouterKeepsSearchesBeyondNewAPICapacityOnLegacy(t *testing.T) {
	_ = CreateLogger()
	cases := []struct {
		name          string
		category      POI.PlaceCategory
		minNumResults uint
		wantNew       int
		wantLegacy    int
	}{
		{"lodging within one page", POI.PlaceCategoryLodging, 20, 1, 0},
		{"lodging beyond one page", POI.PlaceCategoryLodging, 21, 0, 1},
		{"lodging at the endpoint's maximum", POI.PlaceCategoryLodging, 40, 0, 1},
		{"eatery at the endpoint's maximum", POI.PlaceCategoryEatery, 40, 1, 0},
		{"no minimum", POI.PlaceCategoryLodging, 0, 1, 0},
	}
	for _, tc := range cases {
		legacy := &stubSearchClient{}
		placesNew := &stubCategorySearcher{}
		router := NewPlacesNewRouter(legacy, placesNew)
		request := &PlaceSearchRequest{PlaceCat: tc.category, MinNumResults: tc.minNumResults}

		if _, err := router.NearbySearch(context.Background(), request); err != nil {
			t.Fatalf("%s: NearbySearch: %v", tc.name, err)
		}
		if placesNew.calls != tc.wantNew || legacy.nearbySearchCalls != tc.wantLegacy {
			t.Errorf("%s: new client calls = %d, legacy calls = %d, want %d and %d",
				tc.name, placesNew.calls, legacy.nearbySearchCalls, tc.wantNew, tc.wantLegacy)
		}
	}
}
