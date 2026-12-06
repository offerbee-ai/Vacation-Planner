package iowrappers

import (
	"reflect"
	"testing"

	"github.com/weihesdlegend/Vacation-planner/POI"
)

// Nearby Search (New) matches a searched type against a place's secondary types
// too, so an Eatery search can return a hotel that has a restaurant. The adapter
// resolves it to lodging and the write files it under Lodging, where it belongs.
// It must not be served for the Eatery request: callers such as the planner label
// every returned place with the category they asked for, and a warm read of the
// Eatery bucket would never return it.
func TestColdCategorySearchServesOnlyPlacesOfTheRequestedCategory(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)

	hotel := restaurantPlace("hotel")
	hotel.LocationType = POI.LocationTypeLodging
	hotel.Types = []string{"lodging", "restaurant"}
	provider := &foundPlacesSearchClient{places: []POI.Place{restaurantPlace("diner"), hotel}}
	s.searcher = provider
	s.mergeOnWrite = true

	newRequest := func() *PlaceSearchRequest {
		return &PlaceSearchRequest{
			PlaceCat: POI.PlaceCategoryEatery,
			Location: POI.Location{City: "Testville", Latitude: 37.4, Longitude: -122.1},
			Radius:   2000,
		}
	}

	cold, err := s.NearbySearch(ctx, newRequest())
	if err != nil {
		t.Fatalf("cold NearbySearch: %v", err)
	}
	if got, want := placeIDs(cold), []string{"diner"}; !reflect.DeepEqual(got, want) {
		t.Errorf("cold search served %v, want %v: the hotel is not an eatery", got, want)
	}

	// The hotel is still worth keeping: it is stored, under its own category.
	stored, ok := readStoredPlace(t, s.redisClient, "hotel")
	if !ok {
		t.Fatal("the hotel was not stored")
	}
	if stored.LocationType != POI.LocationTypeLodging {
		t.Errorf("stored hotel LocationType = %q, want lodging", stored.LocationType)
	}

	warm, err := s.NearbySearch(ctx, newRequest())
	if err != nil {
		t.Fatalf("warm NearbySearch: %v", err)
	}
	if provider.nearbySearchCalls != 1 {
		t.Fatalf("provider searched %d times, want 1: the second request must be served from the cache", provider.nearbySearchCalls)
	}
	if got, want := placeIDs(warm), placeIDs(cold); !reflect.DeepEqual(got, want) {
		t.Errorf("warm search served %v, cold search served %v: the answer must not depend on cache warmth", got, want)
	}
}
