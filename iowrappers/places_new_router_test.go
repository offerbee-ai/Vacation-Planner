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
