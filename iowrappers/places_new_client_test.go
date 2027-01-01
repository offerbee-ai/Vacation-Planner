package iowrappers

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weihesdlegend/Vacation-planner/POI"
	"github.com/weihesdlegend/Vacation-planner/placesnew"
)

// fakePlacesNewAPI records every request and answers it as Google does: the results
// of every included type, each place once, cut to one page of MaxResultCount.
type fakePlacesNewAPI struct {
	mu       sync.Mutex
	requests []placesnew.SearchNearbyRequest
	results  map[string][]placesnew.Place
	errs     map[string]error
}

func (f *fakePlacesNewAPI) SearchNearby(_ context.Context, req placesnew.SearchNearbyRequest) ([]placesnew.Place, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	var page []placesnew.Place
	seen := make(map[string]bool)
	for _, searched := range req.IncludedTypes {
		if err := f.errs[searched]; err != nil {
			return nil, err
		}
		for _, place := range f.results[searched] {
			if !seen[place.ID] && len(page) < req.MaxResultCount {
				seen[place.ID] = true
				page = append(page, place)
			}
		}
	}
	return page, nil
}

func (f *fakePlacesNewAPI) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// newPlacesNewClientForTest also initializes the package logger, which the adapter
// writes its per-search line to.
func newPlacesNewClientForTest(api placesNewAPI) *PlacesNewClient {
	_ = CreateLogger()
	return NewPlacesNewClient(api)
}

func newAPIPlace(id, primaryType string, types ...string) placesnew.Place {
	return placesnew.Place{
		ID:              id,
		DisplayName:     placesnew.LocalizedText{Text: "Place " + id, LanguageCode: "en"},
		Location:        placesnew.LatLng{Latitude: 37.79, Longitude: -122.41},
		Types:           types,
		PrimaryType:     primaryType,
		BusinessStatus:  "OPERATIONAL",
		Rating:          4.2,
		UserRatingCount: 50,
	}
}

func eateryRequest() *PlaceSearchRequest {
	return &PlaceSearchRequest{
		PlaceCat: POI.PlaceCategoryEatery,
		Location: POI.Location{Latitude: 37.7879, Longitude: -122.4075},
		Radius:   8000,
	}
}

func mondayFirstDescriptions() []string {
	return []string{
		"Monday: 9:00 AM – 5:00 PM", "Tuesday: 9:00 AM – 5:00 PM", "Wednesday: 9:00 AM – 5:00 PM",
		"Thursday: 9:00 AM – 5:00 PM", "Friday: 9:00 AM – 9:00 PM", "Saturday: 10:00 AM – 9:00 PM",
		"Sunday: Closed",
	}
}

func TestPlacesNewNearbySearchIssuesOneRequestPerSearchedType(t *testing.T) {
	api := &fakePlacesNewAPI{}
	client := newPlacesNewClientForTest(api)

	if _, err := client.NearbySearch(context.Background(), eateryRequest()); err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}

	var searched []string
	for _, req := range api.requests {
		if len(req.IncludedTypes) != 1 {
			t.Fatalf("IncludedTypes = %v, want exactly one type per request", req.IncludedTypes)
		}
		searched = append(searched, req.IncludedTypes[0])
		if req.MaxResultCount != 20 {
			t.Errorf("%s: MaxResultCount = %d, want 20", req.IncludedTypes[0], req.MaxResultCount)
		}
		if req.RankPreference != "POPULARITY" {
			t.Errorf("%s: RankPreference = %q, want POPULARITY", req.IncludedTypes[0], req.RankPreference)
		}
		if req.LanguageCode != "en" {
			t.Errorf("%s: LanguageCode = %q, want en", req.IncludedTypes[0], req.LanguageCode)
		}
		if req.RadiusMeters != 8000 {
			t.Errorf("%s: RadiusMeters = %v, want 8000", req.IncludedTypes[0], req.RadiusMeters)
		}
		if req.Center != (placesnew.LatLng{Latitude: 37.7879, Longitude: -122.4075}) {
			t.Errorf("%s: Center = %+v", req.IncludedTypes[0], req.Center)
		}
		if !reflect.DeepEqual(req.FieldMask, PlacesNewNearbyFieldMask) {
			t.Errorf("%s: FieldMask = %v, want PlacesNewNearbyFieldMask", req.IncludedTypes[0], req.FieldMask)
		}
	}
	sort.Strings(searched)
	want := []string{"bakery", "bar", "cafe", "meal_takeaway", "restaurant"}
	if !reflect.DeepEqual(searched, want) {
		t.Errorf("searched types = %v, want %v", searched, want)
	}
}

func TestPlacesNewNearbySearchCapsRadiusAtAPIMaximum(t *testing.T) {
	api := &fakePlacesNewAPI{}
	client := newPlacesNewClientForTest(api)
	request := eateryRequest()
	request.Radius = 80000

	if _, err := client.NearbySearch(context.Background(), request); err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	for _, req := range api.requests {
		if req.RadiusMeters != 50000 {
			t.Errorf("RadiusMeters = %v, want 50000", req.RadiusMeters)
		}
	}
}

func TestPlacesNewNearbySearchResolvesNewOnlyPrimaryType(t *testing.T) {
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"restaurant": {newAPIPlace("taqueria", "mexican_restaurant", "mexican_restaurant", "restaurant", "food")},
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), eateryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 1 {
		t.Fatalf("len(places) = %d, want 1", len(places))
	}
	place := places[0]
	if place.LocationType != POI.LocationTypeRestaurant {
		t.Errorf("LocationType = %q, want restaurant", place.LocationType)
	}
	if len(place.Types) == 0 || place.Types[0] != "restaurant" {
		t.Errorf("Types = %v, want the resolved type first", place.Types)
	}
	wantTypes := []string{"restaurant", "mexican_restaurant", "food"}
	if !reflect.DeepEqual(place.Types, wantTypes) {
		t.Errorf("Types = %v, want %v (resolved type first, no duplicates)", place.Types, wantTypes)
	}
	kept, ok := POI.ReclassifyForCategory(place, POI.PlaceCategoryEatery)
	if !ok {
		t.Fatal("ReclassifyForCategory dropped a restaurant from Eatery")
	}
	if kept.LocationType != POI.LocationTypeRestaurant {
		t.Errorf("reclassified LocationType = %q, want restaurant", kept.LocationType)
	}
}

func TestPlacesNewNearbySearchSkipsUnresolvedAndZeroRatingPlaces(t *testing.T) {
	unrated := newAPIPlace("unrated", "restaurant", "restaurant")
	unrated.UserRatingCount = 0
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"restaurant": {
			newAPIPlace("car-wash", "car_wash", "car_wash"),
			unrated,
			newAPIPlace("kept", "restaurant", "restaurant"),
		},
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), eateryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if got := placeIDs(places); !reflect.DeepEqual(got, []string{"kept"}) {
		t.Errorf("place IDs = %v, want [kept]", got)
	}
}

func TestPlacesNewNearbySearchDedupesAcrossTypes(t *testing.T) {
	shared := newAPIPlace("shared", "cafe", "cafe", "restaurant")
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"cafe":       {shared},
		"restaurant": {shared, newAPIPlace("only-restaurant", "restaurant", "restaurant")},
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), eateryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	// GetPlaceTypes(Eatery) lists cafe before restaurant, so the shared place keeps
	// its position from the cafe response.
	if got := placeIDs(places); !reflect.DeepEqual(got, []string{"shared", "only-restaurant"}) {
		t.Errorf("place IDs = %v, want [shared only-restaurant]", got)
	}
}

func TestPlacesNewNearbySearchFailsWholeSearchWhenOneTypeFails(t *testing.T) {
	api := &fakePlacesNewAPI{
		results: map[string][]placesnew.Place{
			"restaurant": {newAPIPlace("r1", "restaurant", "restaurant")},
		},
		errs: map[string]error{"bakery": errors.New("boom")},
	}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), eateryRequest())
	if err == nil {
		t.Fatal("err = nil, want an error when one searched type fails")
	}
	if places != nil {
		t.Errorf("places = %v, want nil so a partial result is never cached", placeIDs(places))
	}
}

func TestPlacesNewNearbySearchRejectsKeywordRequests(t *testing.T) {
	api := &fakePlacesNewAPI{}
	client := newPlacesNewClientForTest(api)
	request := eateryRequest()
	request.Keyword = "Starbucks"

	if _, err := client.NearbySearch(context.Background(), request); err == nil {
		t.Error("err = nil, want an error for a keyword request")
	}
	if got := api.requestCount(); got != 0 {
		t.Errorf("API received %d requests, want 0", got)
	}
}

func TestPlacesNewNearbySearchRejectsCategoryWithoutSearchedTypes(t *testing.T) {
	api := &fakePlacesNewAPI{}
	client := newPlacesNewClientForTest(api)
	request := eateryRequest()
	request.PlaceCat = POI.PlaceCategory("NoSuchCategory")

	if _, err := client.NearbySearch(context.Background(), request); err == nil {
		t.Error("err = nil, want an error for a category with no searched types")
	}
	if got := api.requestCount(); got != 0 {
		t.Errorf("API received %d requests, want 0", got)
	}
}

func TestPlacesNewNearbySearchMapsFields(t *testing.T) {
	full := placesnew.Place{
		ID:               "full",
		DisplayName:      placesnew.LocalizedText{Text: "Tacos El Primo", LanguageCode: "en"},
		Location:         placesnew.LatLng{Latitude: 37.79, Longitude: -122.41},
		Types:            []string{"restaurant", "food"},
		PrimaryType:      "restaurant",
		BusinessStatus:   "OPERATIONAL",
		FormattedAddress: "1 Main St, San Francisco, CA 94105, USA",
		AdrFormatAddress: `<span class="street-address">1 Main St</span>, <span class="locality">San Francisco</span>, <span class="region">CA</span> <span class="postal-code">94105</span>, <span class="country-name">USA</span>`,
		GoogleMapsURI:    "https://maps.google.com/?cid=1",
		Rating:           4.5,
		UserRatingCount:  321,
		PriceLevel:       "PRICE_LEVEL_MODERATE",
		RegularOpeningHours: &placesnew.OpeningHours{
			WeekdayDescriptions: mondayFirstDescriptions(),
		},
	}
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{"restaurant": {full}}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), eateryRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 1 {
		t.Fatalf("len(places) = %d, want 1", len(places))
	}
	place := places[0]
	if place.ID != "full" {
		t.Errorf("ID = %q", place.ID)
	}
	if place.Name != "Tacos El Primo" {
		t.Errorf("Name = %q", place.Name)
	}
	if place.FormattedAddress != "1 Main St, San Francisco, CA 94105, USA" {
		t.Errorf("FormattedAddress = %q", place.FormattedAddress)
	}
	if place.Address.Locality != "San Francisco" || place.Address.PostalCode != "94105" {
		t.Errorf("Address = %+v, want the adr micro-format parsed", place.Address)
	}
	if place.URL != "https://maps.google.com/?cid=1" {
		t.Errorf("URL = %q", place.URL)
	}
	if place.Rating != 4.5 {
		t.Errorf("Rating = %v", place.Rating)
	}
	if place.UserRatingsTotal != 321 {
		t.Errorf("UserRatingsTotal = %d", place.UserRatingsTotal)
	}
	if place.Location.Latitude != 37.79 || place.Location.Longitude != -122.41 {
		t.Errorf("Location = %+v", place.Location)
	}
	if place.Status != POI.Operational {
		t.Errorf("Status = %q, want OPERATIONAL", place.Status)
	}
	if place.PriceLevel != 2 {
		t.Errorf("PriceLevel = %d, want 2", place.PriceLevel)
	}
	if !strings.HasPrefix(place.Hours[0], "Monday:") || !strings.HasPrefix(place.Hours[6], "Sunday:") {
		t.Errorf("Hours = %v, want Monday first and Sunday last", place.Hours)
	}
	if place.Photo != (POI.PlacePhoto{}) {
		t.Errorf("Photo = %+v, want empty: the new path requests no photos", place.Photo)
	}
	if place.LastUpdatedAt == "" {
		t.Error("LastUpdatedAt is empty")
	}
}

func TestMondayFirstHours(t *testing.T) {
	monday := mondayFirstDescriptions()
	sunday := append([]string{monday[6]}, monday[:6]...)
	french := []string{
		"lundi: 09:00 – 17:00", "mardi: 09:00 – 17:00", "mercredi: 09:00 – 17:00", "jeudi: 09:00 – 17:00",
		"vendredi: 09:00 – 17:00", "samedi: Fermé", "dimanche: Fermé",
	}
	duplicate := append([]string{}, monday...)
	duplicate[6] = "Monday: Closed"

	cases := []struct {
		name   string
		in     []string
		wantOK bool
	}{
		{"monday first is unchanged", monday, true},
		{"sunday first is reordered", sunday, true},
		{"six entries", monday[:6], false},
		{"duplicate day", duplicate, false},
		{"not english", french, false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hours, ok := mondayFirstHours(c.in)
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v", ok, c.wantOK)
			}
			if !ok {
				if hours != nil {
					t.Errorf("hours = %v, want nil when not ok", hours)
				}
				return
			}
			if !reflect.DeepEqual(hours.Hours, monday) {
				t.Errorf("hours = %v, want Monday-first %v", hours.Hours, monday)
			}
		})
	}
}

func TestPriceLevelFromEnum(t *testing.T) {
	cases := map[string]int{
		"":                           0,
		"PRICE_LEVEL_FREE":           0,
		"PRICE_LEVEL_UNSPECIFIED":    0,
		"PRICE_LEVEL_INEXPENSIVE":    1,
		"PRICE_LEVEL_MODERATE":       2,
		"PRICE_LEVEL_EXPENSIVE":      3,
		"PRICE_LEVEL_VERY_EXPENSIVE": 4,
		"SOMETHING_NEW":              0,
	}
	for level, want := range cases {
		if got := priceLevelFromEnum(level); got != want {
			t.Errorf("priceLevelFromEnum(%q) = %d, want %d", level, got, want)
		}
	}
}

// Billing guard, mirroring TestDetailedSearchFieldsMask: a single Atmosphere-tier
// field, a photo or a wildcard moves every category search to a dearer SKU.
func TestPlacesNewNearbyFieldMaskStaysOffAtmosphereTier(t *testing.T) {
	banned := map[string]bool{
		"places.editorialSummary":  true,
		"places.paymentOptions":    true,
		"places.reviews":           true,
		"places.photos":            true,
		"places.generativeSummary": true,
		"*":                        true,
	}
	if len(PlacesNewNearbyFieldMask) == 0 {
		t.Fatal("PlacesNewNearbyFieldMask is empty")
	}
	for _, field := range PlacesNewNearbyFieldMask {
		if banned[field] || strings.Contains(field, "*") {
			t.Errorf("PlacesNewNearbyFieldMask holds %q, which raises the billing tier", field)
		}
		if !strings.HasPrefix(field, "places.") {
			t.Errorf("PlacesNewNearbyFieldMask entry %q is not a places.* path", field)
		}
	}
}

func TestRestoreCachedDetailsFillsMissingPhoto(t *testing.T) {
	storedPhoto := POI.PlacePhoto{Reference: "stored-ref", Height: 300, Width: 500}
	freshPhoto := POI.PlacePhoto{Reference: "fresh-ref", Height: 100, Width: 100}
	places := []POI.Place{
		{ID: "no-photo"},
		{ID: "has-photo", Photo: freshPhoto},
	}
	cached := map[string]POI.Place{
		"no-photo":  {ID: "no-photo", Photo: storedPhoto},
		"has-photo": {ID: "has-photo", Photo: storedPhoto},
	}

	restoreCachedDetails(places, cached)

	if places[0].Photo != storedPhoto {
		t.Errorf("missing photo = %+v, want the stored photo", places[0].Photo)
	}
	if places[1].Photo != freshPhoto {
		t.Errorf("fresh photo = %+v, want it left alone", places[1].Photo)
	}
}

// blockingPlacesNewAPI never answers until its context ends, like a hung Google.
type blockingPlacesNewAPI struct{}

func (blockingPlacesNewAPI) SearchNearby(ctx context.Context, _ placesnew.SearchNearbyRequest) ([]placesnew.Place, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPlacesNewNearbySearchGivesUpWithinItsOwnBudget(t *testing.T) {
	client := newPlacesNewClientForTest(blockingPlacesNewAPI{})
	client.timeout = 30 * time.Millisecond

	start := time.Now()
	places, err := client.NearbySearch(context.Background(), eateryRequest())
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if places != nil {
		t.Errorf("places = %v, want nil", placeIDs(places))
	}
	if elapsed > 2*time.Second {
		t.Errorf("NearbySearch took %s with a 30ms budget; the caller's context has no deadline, so only the adapter's own budget can end it", elapsed)
	}
}

// OfferBee abandons a geo request after 15 seconds (GEO_SERVICE_TIMEOUT_MS). A
// hung Places API (New) attempt followed by a full legacy search must fit inside
// that, or a Google brownout turns the fallback into an outage: the caller's
// cancel aborts the legacy search, nothing is cached, and the next request waits
// all over again.
func TestPlacesNewSearchTimeoutLeavesRoomForLegacyFallback(t *testing.T) {
	const callerBudget = 15 * time.Second
	if total := PlacesNewSearchTimeout + GoogleMapsSearchTimeout; total >= callerBudget {
		t.Errorf("new attempt (%s) + legacy fallback (%s) = %s, want under the caller's %s",
			PlacesNewSearchTimeout, GoogleMapsSearchTimeout, total, callerBudget)
	}
	if got := NewPlacesNewClient(&fakePlacesNewAPI{}).timeout; got != PlacesNewSearchTimeout {
		t.Errorf("default timeout = %s, want PlacesNewSearchTimeout (%s)", got, PlacesNewSearchTimeout)
	}
}

// Only a place that is open may be shown. PoiSearcher's default filter hides
// everything that is not OPERATIONAL, so this runs the adapter and that filter
// together, on both the cold-search response and a later cache read.
//
// A place Google explicitly reports as closed, or not yet open, is never served
// however well reviewed it is. A place with no status at all is served only when
// its reviews say it is worth showing: at least placesNewStatuslessMinRating
// stars from at least placesNewStatuslessMinRatingCount reviewers.
func TestPlacesNewOnlyOpenPlacesAreServed(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	place := func(id, status string, rating float32, ratingCount int) placesnew.Place {
		result := newAPIPlace(id, "restaurant", "restaurant")
		result.BusinessStatus = status
		result.Rating = rating
		result.UserRatingCount = ratingCount
		return result
	}
	results := []placesnew.Place{
		place("open", "OPERATIONAL", 3.1, 4),
		place("closed-temporarily", "CLOSED_TEMPORARILY", 4.8, 2000),
		place("closed-permanently", "CLOSED_PERMANENTLY", 4.8, 2000),
		place("future-opening", "FUTURE_OPENING", 4.8, 2000),
		place("no-status-popular", "", 4.5, 500),
		place("no-status-at-threshold", "", 4.0, 50),
		place("unspecified-popular", "BUSINESS_STATUS_UNSPECIFIED", 4.6, 300),
		place("no-status-few-reviews", "", 4.9, 49),
		place("no-status-low-rating", "", 3.9, 900),
	}
	want := []string{"no-status-at-threshold", "no-status-popular", "open", "unspecified-popular"}

	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{"restaurant": results}}
	client := newPlacesNewClientForTest(api)
	request := eateryRequest()

	found, err := client.NearbySearch(ctx, request)
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(found) != len(results) {
		t.Fatalf("adapter returned %d places, want all %d so closures are persisted", len(found), len(results))
	}

	persisted, err := s.persistAndFilterSearchResults(ctx, request, found)
	if err != nil {
		t.Fatalf("persistAndFilterSearchResults: %v", err)
	}
	served := placeIDs(persisted)
	sort.Strings(served)
	if !reflect.DeepEqual(served, want) {
		t.Errorf("cold search served %v, want %v", served, want)
	}

	// The cache read looks at a bounded number of nearest candidates, so ask for
	// enough that every stored place is considered.
	readRequest := *request
	readRequest.MinNumResults = uint(len(results))
	cached, err := s.redisClient.NearbySearch(ctx, &readRequest)
	if err != nil {
		t.Fatalf("RedisClient.NearbySearch: %v", err)
	}
	fromCache := placeIDs(cached)
	sort.Strings(fromCache)
	if !reflect.DeepEqual(fromCache, want) {
		t.Errorf("cache read served %v, want %v", fromCache, want)
	}
}

// apiPlaces returns n distinct places of one type.
func apiPlaces(idPrefix, placeType string, n int) []placesnew.Place {
	places := make([]placesnew.Place, n)
	for i := range places {
		places[i] = newAPIPlace(fmt.Sprintf("%s-%d", idPrefix, i), placeType, placeType)
	}
	return places
}

func wellnessRequest(minNumResults uint) *PlaceSearchRequest {
	return &PlaceSearchRequest{
		PlaceCat:      POI.PlaceCategoryWellness,
		Location:      POI.Location{Latitude: 37.7879, Longitude: -122.4075},
		Radius:        8000,
		MinNumResults: minNumResults,
	}
}

// Each searched type returns at most one page of 20 and the API cannot page. In an
// area with 40 gyms and few spas or pharmacies, a request for 40 gets 20 gyms: the
// spare room in the other types' pages is no use to the gyms. The legacy client can
// fetch the next page of gyms, so the search is handed to it. The caller would
// otherwise stamp the short answer fresh and hide the rest for the refresh window.
func TestPlacesNewNearbySearchAsksForPagingWhenAFullPageLeavesTheRequestShort(t *testing.T) {
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"gym":      apiPlaces("gym", "gym", placesNewMaxResultCount),
		"spa":      apiPlaces("spa", "spa", 3),
		"pharmacy": apiPlaces("pharmacy", "pharmacy", 2),
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), wellnessRequest(40))
	if !errors.Is(err, ErrPlacesNewNeedsPaging) {
		t.Fatalf("err = %v, want ErrPlacesNewNeedsPaging", err)
	}
	if len(places) != 0 {
		t.Errorf("returned %d places with the error, want none: a short answer must not be served", len(places))
	}
}

// With no full page the API has returned everything in range. Paging would find
// nothing more, so the short answer is the answer.
func TestPlacesNewNearbySearchAnswersShortWhenNoTypeFilledItsPage(t *testing.T) {
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"gym":      apiPlaces("gym", "gym", placesNewMaxResultCount-1),
		"spa":      apiPlaces("spa", "spa", 3),
		"pharmacy": apiPlaces("pharmacy", "pharmacy", 2),
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), wellnessRequest(40))
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != placesNewMaxResultCount-1+3+2 {
		t.Errorf("returned %d places, want all %d found", len(places), placesNewMaxResultCount-1+3+2)
	}
}

func visitRequest(minNumResults uint) *PlaceSearchRequest {
	return &PlaceSearchRequest{PlaceCat: POI.PlaceCategoryVisit, Radius: 8000, MinNumResults: minNumResults}
}

// Google bills per request, so a Visit search names several types in each.
func TestPlacesNewNearbySearchGroupsVisitTypes(t *testing.T) {
	api := &fakePlacesNewAPI{}
	client := newPlacesNewClientForTest(api)

	if _, err := client.NearbySearch(context.Background(), visitRequest(20)); err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}

	var searched []string
	for _, req := range api.requests {
		searched = append(searched, strings.Join(req.IncludedTypes, "+"))
	}
	sort.Strings(searched)
	want := []string{
		"amusement_park+movie_theater+bowling_alley+zoo+aquarium+stadium",
		"art_gallery+museum+tourist_attraction",
		"park",
	}
	if !reflect.DeepEqual(searched, want) {
		t.Errorf("searched %v, want %v", searched, want)
	}
}

// Types that share a request share its page: 19 museums and 3 galleries fill one page
// of 20 between them, so two of those places are missing and only paging can find them.
func TestPlacesNewNearbySearchAsksForPagingWhenAGroupFillsItsPageTogether(t *testing.T) {
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"museum":      apiPlaces("museum", "museum", placesNewMaxResultCount-1),
		"art_gallery": apiPlaces("gallery", "art_gallery", 3),
		"park":        apiPlaces("park", "park", 2),
	}}
	client := newPlacesNewClientForTest(api)

	if _, err := client.NearbySearch(context.Background(), visitRequest(40)); !errors.Is(err, ErrPlacesNewNeedsPaging) {
		t.Fatalf("err = %v, want ErrPlacesNewNeedsPaging", err)
	}

	// OfferBee asks for 20 per category, which any full page meets, so its searches
	// are answered from the grouped request and never pay for a legacy search.
	if _, err := client.NearbySearch(context.Background(), visitRequest(20)); err != nil {
		t.Fatalf("a request for 20: %v, want it answered without paging", err)
	}
}

func TestPlacesNewNearbySearchAnswersWhenFullPagesMeetTheMinimum(t *testing.T) {
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{
		"gym":      apiPlaces("gym", "gym", placesNewMaxResultCount),
		"spa":      apiPlaces("spa", "spa", placesNewMaxResultCount),
		"pharmacy": apiPlaces("pharmacy", "pharmacy", 2),
	}}
	client := newPlacesNewClientForTest(api)

	places, err := client.NearbySearch(context.Background(), wellnessRequest(40))
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(places) != 2*placesNewMaxResultCount+2 {
		t.Errorf("returned %d places, want %d", len(places), 2*placesNewMaxResultCount+2)
	}
}

// The minimum is counted the way the legacy client counts it: every result the
// API returned, before any is dropped. Handing a search to legacy only helps when
// legacy would fetch another page, and legacy stops as soon as the raw results
// reach the minimum. Here a full page of 20 holds a closed hotel, an unrated one
// and a restaurant with rooms: 17 can be served, but legacy would read the same
// 20 and stop too, so falling back would buy the same page a second time.
func TestPlacesNewNearbySearchKeepsASearchTheLegacyClientWouldNotPage(t *testing.T) {
	lodging := apiPlaces("hotel", "lodging", placesNewMaxResultCount-3)
	closed := newAPIPlace("closed-hotel", "lodging", "lodging")
	closed.BusinessStatus = "CLOSED_PERMANENTLY"
	unrated := newAPIPlace("unrated-hotel", "lodging", "lodging")
	unrated.UserRatingCount = 0
	lodging = append(lodging, closed, unrated, newAPIPlace("diner-with-rooms", "restaurant", "restaurant", "lodging"))
	api := &fakePlacesNewAPI{results: map[string][]placesnew.Place{"lodging": lodging}}
	client := newPlacesNewClientForTest(api)

	request := &PlaceSearchRequest{PlaceCat: POI.PlaceCategoryLodging, Radius: 8000, MinNumResults: placesNewMaxResultCount}
	places, err := client.NearbySearch(context.Background(), request)
	if err != nil {
		t.Fatalf("NearbySearch: %v, want the page served: the legacy client would not page here either", err)
	}
	if len(places) != placesNewMaxResultCount-1 {
		t.Errorf("returned %d places, want %d (all but the unrated one)", len(places), placesNewMaxResultCount-1)
	}
}
