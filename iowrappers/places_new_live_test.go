package iowrappers

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/weihesdlegend/Vacation-planner/POI"
	"github.com/weihesdlegend/Vacation-planner/placesnew"
	"github.com/weihesdlegend/Vacation-planner/utils"
	"googlemaps.github.io/maps"
)

// The live parity run answers four things Google's documentation does not settle
// about serving category search from Places API (New):
//
//  1. does a place carry the same ID in both APIs (if not, every place would be
//     stored twice);
//  2. does POI.ResolveLegacyLocationType put a place in the category the legacy
//     API's own types put it in;
//  3. how many places resolve to no legacy type at all;
//  4. do weekdayDescriptions arrive in a shape mondayFirstHours accepts;
//  5. does the resolved type earn the same card reward as the legacy type — the
//     category can agree while the reward does not ("store" is department-store
//     spend, "supermarket" is grocery).
//
// Run it with both keys set:
//
//	PLACES_NEW_LIVE_API_KEY=... MAPS_CLIENT_API_KEY=... \
//	  go test ./iowrappers/ -run TestLivePlacesNewParity -v
//
// It makes 27 legacy and 27 new Nearby Search requests (3 locations x 9 types).
// CI sets neither key.
const (
	parityRadiusMeters      = 8000
	paritySamePlaceMeters   = 50.0
	parityMinIDIdentity     = 0.95
	parityMinCategoryAgree  = 0.95
	parityMaxUnresolved     = 0.02
	parityMinHoursShapeOK   = 0.95
	parityMinRewardAgree    = 0.95
	parityPerRequestTimeout = 20 * time.Second
)

// paritySearchedTypes is the sample of searched types, at least one per category
// (TestParitySampleCoversEveryCategory).
var paritySearchedTypes = []string{
	"restaurant", "cafe", // Eatery
	"supermarket", "store", // Shopping
	"lodging",         // Lodging
	"pharmacy", "gym", // Wellness
	"tourist_attraction", "park", // Visit
}

// parityRewardGroups mirrors OfferBee's PLACE_TYPE_TO_REWARD
// (packages/backend/convex/cardRewards.ts): the card-reward bucket each wire
// LocationType earns. "none" is its explicit null, the base rate. Two types in the
// same group are interchangeable to a user asking which card to pay with; two
// types in different groups are a wrong answer.
var parityRewardGroups = map[POI.LocationType]string{
	POI.LocationTypeRestaurant: "dining", POI.LocationTypeCafe: "dining", POI.LocationTypeBar: "dining",
	POI.LocationTypeBakery: "dining", POI.LocationTypeMealTakeaway: "dining",
	POI.LocationTypeMealDelivery: "dining", POI.LocationTypeNightClub: "dining",

	POI.LocationTypeSupermarket: "grocery", POI.LocationTypeGroceryOrSupermarket: "grocery",

	POI.LocationTypeShoppingMall: "department", POI.LocationTypeDepartmentStore: "department",
	POI.LocationTypeClothingStore: "department", POI.LocationTypeStore: "department",

	POI.LocationTypeLodging:    "hotel",
	POI.LocationTypePharmacy:   "drugstore",
	POI.LocationTypeDrugstore:  "drugstore",
	POI.LocationTypeGasStation: "gas",

	POI.LocationTypeTouristAttraction: "entertainment", POI.LocationTypeZoo: "entertainment",
	POI.LocationTypeAquarium: "entertainment", POI.LocationTypeMovieTheater: "entertainment",
	POI.LocationTypeStadium: "entertainment", POI.LocationTypeBowlingAlley: "entertainment",
	POI.LocationTypeMuseum: "entertainment", POI.LocationTypeGallery: "entertainment",
	POI.LocationTypeAmusementPark: "entertainment",

	POI.LocationTypePark: "none", POI.LocationTypeGym: "none", POI.LocationTypeSpa: "none",
	POI.LocationTypeBeautySalon: "none", POI.LocationTypeHairCare: "none",
	POI.LocationTypeConvenienceStore: "none", POI.LocationTypeLiquorStore: "none",
	POI.LocationTypeHardwareStore: "none", POI.LocationTypeHomeGoodsStore: "none",
	POI.LocationTypeElectronicsStore: "none", POI.LocationTypeFurnitureStore: "none",
	POI.LocationTypeBookStore: "none", POI.LocationTypeShoeStore: "none",
	POI.LocationTypeJewelryStore: "none", POI.LocationTypePetStore: "none",
	POI.LocationTypeBicycleStore: "none", POI.LocationTypeFlorist: "none",
}

// parityPlace is the part of a place either API reports that the comparison needs.
type parityPlace struct {
	id, name    string
	status      string
	lat, lng    float64
	types       []string
	primaryType string   // new API only
	hours       []string // new API only; nil when the place has none
	hasHours    bool     // new API only
}

// parityTally accumulates the four measurements across every (location, type)
// cell. Each is keyed by place ID so a place returned in two cells counts once.
type parityTally struct {
	// samePlace maps "newID|legacyID" for a name-and-position match to whether the
	// two IDs are identical.
	samePlace map[string]bool
	// categoryAgree maps an ID present in both responses, whose legacy types are
	// mapped, to whether both sides land in the same category.
	categoryAgree map[string]bool
	// resolved maps every new place ID to whether it resolved to a legacy type.
	resolved map[string]bool
	// rewardAgree is categoryAgree's population, measured on the reward group of
	// the exact type instead of the category.
	rewardAgree map[string]bool
	// hoursOK maps every new place ID that carries hours to whether they parse.
	hoursOK map[string]bool
	// shared holds the IDs present in both responses that were already compared.
	shared map[string]bool

	unresolvedPrimaryTypes map[string]int
	categoryDisagreements  []string
	rewardDisagreements    []string
	// typeMismatches lists shared IDs whose exact types differ. Logged, not gated:
	// cafe against bakery is a difference no user sees.
	typeMismatches []string
	// statusChanges lists shared IDs whose business status differs. Logged, not
	// gated: a place that loses OPERATIONAL is hidden from every response.
	statusChanges []string
	badHours      []string
}

func newParityTally() *parityTally {
	return &parityTally{
		samePlace:              make(map[string]bool),
		categoryAgree:          make(map[string]bool),
		rewardAgree:            make(map[string]bool),
		resolved:               make(map[string]bool),
		hoursOK:                make(map[string]bool),
		shared:                 make(map[string]bool),
		unresolvedPrimaryTypes: make(map[string]int),
	}
}

// observe records one cell and returns how many IDs the two responses share.
func (tally *parityTally) observe(legacyPlaces, newPlaces []parityPlace) (idOverlap int) {
	legacyByID := make(map[string]parityPlace, len(legacyPlaces))
	for _, legacyPlace := range legacyPlaces {
		legacyByID[legacyPlace.id] = legacyPlace
	}

	for _, newPlace := range newPlaces {
		resolvedType := POI.ResolveLegacyLocationType(newPlace.primaryType, newPlace.types)
		if _, counted := tally.resolved[newPlace.id]; !counted {
			tally.resolved[newPlace.id] = resolvedType != POI.LocationTypeAny
			if resolvedType == POI.LocationTypeAny {
				tally.unresolvedPrimaryTypes[newPlace.primaryType]++
			}
		}

		if newPlace.hasHours {
			if _, counted := tally.hoursOK[newPlace.id]; !counted {
				_, ok := mondayFirstHours(newPlace.hours)
				tally.hoursOK[newPlace.id] = ok
				if !ok {
					tally.badHours = append(tally.badHours, fmt.Sprintf("%s: %q", newPlace.name, newPlace.hours))
				}
			}
		}

		for _, legacyPlace := range legacyPlaces {
			if !strings.EqualFold(strings.TrimSpace(newPlace.name), strings.TrimSpace(legacyPlace.name)) {
				continue
			}
			distance := utils.HaversineDist(
				[]float64{newPlace.lat, newPlace.lng}, []float64{legacyPlace.lat, legacyPlace.lng})
			if distance <= paritySamePlaceMeters {
				tally.samePlace[newPlace.id+"|"+legacyPlace.id] = newPlace.id == legacyPlace.id
			}
		}

		legacyPlace, inBoth := legacyByID[newPlace.id]
		if !inBoth {
			continue
		}
		idOverlap++
		if tally.shared[newPlace.id] {
			continue
		}
		tally.shared[newPlace.id] = true

		if legacyPlace.status != newPlace.status {
			tally.statusChanges = append(tally.statusChanges, fmt.Sprintf(
				"%s: legacy %q | new %q", newPlace.name, legacyPlace.status, newPlace.status))
		}

		// PrimaryLocationType is what the legacy category path puts on the wire after
		// ReclassifyForCategory, so it is the value the new path has to match.
		legacyType := POI.PrimaryLocationType(legacyPlace.types)
		legacyCategory, legacyMapped := POI.GetPlaceCategory(legacyType)
		if !legacyMapped {
			continue
		}
		describe := fmt.Sprintf("%s: legacy %q %v | new %q (primary %q) %v",
			newPlace.name, legacyType, legacyPlace.types, resolvedType, newPlace.primaryType, newPlace.types)

		newCategory, newMapped := POI.GetPlaceCategory(resolvedType)
		categoryAgrees := newMapped && newCategory == legacyCategory
		tally.categoryAgree[newPlace.id] = categoryAgrees
		if !categoryAgrees {
			tally.categoryDisagreements = append(tally.categoryDisagreements, describe)
		}

		rewardAgrees := newMapped && parityRewardGroups[resolvedType] == parityRewardGroups[legacyType]
		tally.rewardAgree[newPlace.id] = rewardAgrees
		if !rewardAgrees {
			tally.rewardDisagreements = append(tally.rewardDisagreements, fmt.Sprintf(
				"%s — reward %q vs %q", describe, parityRewardGroups[legacyType], parityRewardGroups[resolvedType]))
		}

		if resolvedType != legacyType {
			tally.typeMismatches = append(tally.typeMismatches, describe)
		}
	}
	return idOverlap
}

// fraction returns the share of true values and the sample size.
func fraction(observations map[string]bool) (share float64, total int) {
	if len(observations) == 0 {
		return 0, 0
	}
	hits := 0
	for _, hit := range observations {
		if hit {
			hits++
		}
	}
	return float64(hits) / float64(len(observations)), len(observations)
}

// The tally is the go/no-go arithmetic, so it is checked without Google: one
// place matching on ID, one matching on name and position under a different ID,
// one whose category agrees but whose reward group does not, one new-only place
// that resolves to nothing, one with Sunday-first hours.
func TestParityTallyMeasuresEachThreshold(t *testing.T) {
	sundayFirst := []string{
		"Sunday: Closed", "Monday: 9:00 AM – 5:00 PM", "Tuesday: 9:00 AM – 5:00 PM",
		"Wednesday: 9:00 AM – 5:00 PM", "Thursday: 9:00 AM – 5:00 PM", "Friday: 9:00 AM – 5:00 PM",
		"Saturday: Closed",
	}
	legacyPlaces := []parityPlace{
		{id: "same", name: "Tacos El Primo", lat: 37.79, lng: -122.41, status: "OPERATIONAL", types: []string{"restaurant", "food"}},
		{id: "old-id", name: "Corner Market", lat: 37.80, lng: -122.42, status: "OPERATIONAL", types: []string{"supermarket", "store"}},
		{id: "hotel", name: "Grand Hotel", lat: 37.81, lng: -122.43, status: "OPERATIONAL", types: []string{"lodging"}},
		{id: "asian-market", name: "Lucky Market", lat: 37.83, lng: -122.45, status: "OPERATIONAL", types: []string{"supermarket", "grocery_or_supermarket", "store"}},
	}
	newPlaces := []parityPlace{
		{id: "same", name: "tacos el primo", lat: 37.79, lng: -122.41, status: "OPERATIONAL", primaryType: "mexican_restaurant",
			types: []string{"mexican_restaurant", "restaurant"}, hasHours: true, hours: sundayFirst},
		{id: "new-id", name: "Corner Market", lat: 37.80, lng: -122.42, status: "OPERATIONAL", primaryType: "grocery_store",
			types: []string{"grocery_store"}, hasHours: true, hours: []string{"Open 24 hours"}},
		// Same ID as the legacy hotel, but resolved into Eatery: a category disagreement.
		{id: "hotel", name: "Grand Hotel Bar", lat: 37.81, lng: -122.43, status: "OPERATIONAL", primaryType: "bar", types: []string{"bar"}},
		// Same category (Shopping) as legacy, but "store" earns the department-store
		// reward where legacy's "supermarket" earns grocery. No business status either.
		{id: "asian-market", name: "Lucky Market", lat: 37.83, lng: -122.45, primaryType: "asian_grocery_store",
			types: []string{"asian_grocery_store", "store"}},
		{id: "wash", name: "Car Wash", lat: 37.82, lng: -122.44, status: "OPERATIONAL", primaryType: "car_wash", types: []string{"car_wash"}},
	}

	tally := newParityTally()
	if overlap := tally.observe(legacyPlaces, newPlaces); overlap != 3 {
		t.Errorf("ID overlap = %d, want 3", overlap)
	}
	// Observing the same cell again must not change any share.
	tally.observe(legacyPlaces, newPlaces)

	check := func(name string, observations map[string]bool, wantHits, wantTotal int) {
		t.Helper()
		share, total := fraction(observations)
		if total != wantTotal || share != float64(wantHits)/float64(wantTotal) {
			t.Errorf("%s = %v of %d, want %d of %d", name, share, total, wantHits, wantTotal)
		}
	}
	check("same-place ID identity", tally.samePlace, 2, 3)
	check("category agreement", tally.categoryAgree, 2, 3)
	check("reward agreement", tally.rewardAgree, 1, 3)
	check("resolved", tally.resolved, 4, 5)
	check("hours shape", tally.hoursOK, 1, 2)

	if tally.unresolvedPrimaryTypes["car_wash"] != 1 {
		t.Errorf("unresolved primary types = %v, want car_wash once", tally.unresolvedPrimaryTypes)
	}
	if len(tally.categoryDisagreements) != 1 || len(tally.rewardDisagreements) != 2 || len(tally.badHours) != 1 {
		t.Errorf("category disagreements = %d, reward disagreements = %d, bad hours = %d, want 1, 2 and 1",
			len(tally.categoryDisagreements), len(tally.rewardDisagreements), len(tally.badHours))
	}
	// "same": legacy restaurant vs new restaurant is an exact match; the other two
	// shared IDs are not.
	if len(tally.typeMismatches) != 2 {
		t.Errorf("exact type mismatches = %d, want 2", len(tally.typeMismatches))
	}
	if len(tally.statusChanges) != 1 {
		t.Errorf("business status changes = %d, want 1 (the place with no status)", len(tally.statusChanges))
	}
}

// OfferBee sends every category on each Best card and dwell request, so the
// sample has to reach every one of them; Visit and Wellness are where the new
// vocabulary's primary types differ most from the legacy ones.
func TestParitySampleCoversEveryCategory(t *testing.T) {
	covered := make(map[POI.PlaceCategory]bool)
	for _, searchedType := range paritySearchedTypes {
		category, mapped := POI.GetPlaceCategory(POI.LocationType(searchedType))
		if !mapped {
			t.Errorf("sample type %q is not a mapped type", searchedType)
			continue
		}
		searched := false
		for _, placeType := range POI.GetPlaceTypes(category) {
			if string(placeType) == searchedType {
				searched = true
			}
		}
		if !searched {
			t.Errorf("sample type %q is not one the %s search issues", searchedType, category)
		}
		covered[category] = true
	}
	for _, category := range POI.AllPlaceCategories {
		if !covered[category] {
			t.Errorf("the parity sample searches no %s type", category)
		}
	}
}

// Every type the service can put on the wire has a reward group, so a new mapped
// type cannot slip past the reward-agreement measure as "unknown".
func TestParityRewardGroupCoversEveryMappedType(t *testing.T) {
	for _, locationType := range POI.MappedLocationTypes() {
		if _, ok := parityRewardGroups[locationType]; !ok {
			t.Errorf("mapped type %q has no reward group in parityRewardGroups", locationType)
		}
	}
	for locationType := range parityRewardGroups {
		if _, mapped := POI.GetPlaceCategory(locationType); !mapped {
			t.Errorf("parityRewardGroups holds %q, which is not a mapped type", locationType)
		}
	}
}

func TestLivePlacesNewParity(t *testing.T) {
	newKey := os.Getenv("PLACES_NEW_LIVE_API_KEY")
	legacyKey := os.Getenv("MAPS_CLIENT_API_KEY")
	if newKey == "" || legacyKey == "" {
		t.Skip("set PLACES_NEW_LIVE_API_KEY and MAPS_CLIENT_API_KEY to run the live parity check (54 billable requests)")
	}

	newClient, err := placesnew.New(placesnew.Options{APIKey: newKey})
	if err != nil {
		t.Fatalf("placesnew.New: %v", err)
	}
	legacyClient, err := maps.NewClient(maps.WithAPIKey(legacyKey))
	if err != nil {
		t.Fatalf("maps.NewClient: %v", err)
	}

	locations := []struct {
		name     string
		lat, lng float64
	}{
		{"San Francisco CA", 37.7879, -122.4075},
		{"Plano TX", 33.0198, -96.6989},
		{"Bozeman MT", 45.6770, -111.0429},
	}
	tally := newParityTally()
	sampleHoursLogged := false
	t.Logf("%-18s %-12s %6s %4s %10s", "location", "type", "legacy", "new", "ID overlap")
	for _, location := range locations {
		for _, searchedType := range paritySearchedTypes {
			legacyPlaces := liveLegacyNearby(t, legacyClient, location.lat, location.lng, searchedType)
			newPlaces := liveNewNearby(t, newClient, location.lat, location.lng, searchedType)
			overlap := tally.observe(legacyPlaces, newPlaces)
			t.Logf("%-18s %-12s %6d %4d %10d", location.name, searchedType, len(legacyPlaces), len(newPlaces), overlap)

			if !sampleHoursLogged {
				for _, newPlace := range newPlaces {
					if newPlace.hasHours {
						t.Logf("sample weekdayDescriptions (%s): %q", newPlace.name, newPlace.hours)
						sampleHoursLogged = true
						break
					}
				}
			}
		}
	}

	if len(tally.unresolvedPrimaryTypes) > 0 {
		primaryTypes := make([]string, 0, len(tally.unresolvedPrimaryTypes))
		for primaryType := range tally.unresolvedPrimaryTypes {
			primaryTypes = append(primaryTypes, primaryType)
		}
		sort.Strings(primaryTypes)
		for _, primaryType := range primaryTypes {
			t.Logf("unresolved primaryType %q: %d", primaryType, tally.unresolvedPrimaryTypes[primaryType])
		}
	}
	for _, disagreement := range tally.categoryDisagreements {
		t.Logf("category disagreement — %s", disagreement)
	}
	for _, disagreement := range tally.rewardDisagreements {
		t.Logf("reward disagreement — %s", disagreement)
	}
	for _, mismatch := range tally.typeMismatches {
		t.Logf("exact type differs (not gated) — %s", mismatch)
	}
	for _, change := range tally.statusChanges {
		t.Logf("business status differs (not gated) — %s", change)
	}
	for _, badHours := range tally.badHours {
		t.Logf("hours not accepted — %s", badHours)
	}

	identity, pairs := fraction(tally.samePlace)
	agreement, compared := fraction(tally.categoryAgree)
	resolvedShare, newTotal := fraction(tally.resolved)
	hoursShare, withHours := fraction(tally.hoursOK)
	rewardShare, rewardCompared := fraction(tally.rewardAgree)
	t.Logf("1. ID identity:        %.1f%% of %d same-place pairs (need >= %.0f%%)", identity*100, pairs, parityMinIDIdentity*100)
	t.Logf("2. category agreement: %.1f%% of %d shared IDs (need >= %.0f%%)", agreement*100, compared, parityMinCategoryAgree*100)
	t.Logf("3. unresolved:         %.1f%% of %d new places (need <= %.0f%%)", (1-resolvedShare)*100, newTotal, parityMaxUnresolved*100)
	t.Logf("4. hours shape:        %.1f%% of %d places with hours (need >= %.0f%%)", hoursShare*100, withHours, parityMinHoursShapeOK*100)
	t.Logf("5. reward agreement:   %.1f%% of %d shared IDs (need >= %.0f%%)", rewardShare*100, rewardCompared, parityMinRewardAgree*100)
	t.Logf("   exact type differs on %d of %d shared IDs; business status differs on %d of %d",
		len(tally.typeMismatches), rewardCompared, len(tally.statusChanges), len(tally.shared))

	// A threshold with nothing to measure is a failed run, not a passed one.
	if pairs == 0 || compared == 0 || newTotal == 0 || withHours == 0 {
		t.Fatalf("not enough data to judge: %d same-place pairs, %d shared IDs, %d new places, %d with hours",
			pairs, compared, newTotal, withHours)
	}
	if identity < parityMinIDIdentity {
		t.Errorf("STOP: only %.1f%% of same-place pairs share an ID; places would be stored twice", identity*100)
	}
	if agreement < parityMinCategoryAgree {
		t.Errorf("category agreement %.1f%% is below %.0f%%: adjust newTypeAliases / legacyTypePriority", agreement*100, parityMinCategoryAgree*100)
	}
	if 1-resolvedShare > parityMaxUnresolved {
		t.Errorf("%.1f%% of new places resolve to no legacy type (limit %.0f%%)", (1-resolvedShare)*100, parityMaxUnresolved*100)
	}
	if rewardShare < parityMinRewardAgree {
		t.Errorf("reward agreement %.1f%% is below %.0f%%: users would be told the wrong card; adjust newTypeAliases / legacyTypePriority",
			rewardShare*100, parityMinRewardAgree*100)
	}
	if hoursShare < parityMinHoursShapeOK {
		t.Errorf("only %.1f%% of weekdayDescriptions pass mondayFirstHours (need %.0f%%)", hoursShare*100, parityMinHoursShapeOK*100)
	}
}

func liveLegacyNearby(t *testing.T, client *maps.Client, lat, lng float64, placeType string) []parityPlace {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), parityPerRequestTimeout)
	defer cancel()

	resp, err := client.NearbySearch(ctx, &maps.NearbySearchRequest{
		Location: &maps.LatLng{Lat: lat, Lng: lng},
		Radius:   parityRadiusMeters,
		Type:     maps.PlaceType(placeType),
		RankBy:   maps.RankBy("prominence"),
	})
	if err != nil {
		t.Fatalf("legacy Nearby Search (%s at %v,%v): %v", placeType, lat, lng, err)
	}
	places := make([]parityPlace, 0, len(resp.Results))
	for _, result := range resp.Results {
		places = append(places, parityPlace{
			id:     result.PlaceID,
			name:   result.Name,
			status: result.BusinessStatus,
			lat:    result.Geometry.Location.Lat,
			lng:    result.Geometry.Location.Lng,
			types:  result.Types,
		})
	}
	return places
}

func liveNewNearby(t *testing.T, client *placesnew.Client, lat, lng float64, placeType string) []parityPlace {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), parityPerRequestTimeout)
	defer cancel()

	results, err := client.SearchNearby(ctx, placesnew.SearchNearbyRequest{
		IncludedTypes:  []string{placeType},
		Center:         placesnew.LatLng{Latitude: lat, Longitude: lng},
		RadiusMeters:   parityRadiusMeters,
		MaxResultCount: placesNewMaxResultCount,
		RankPreference: placesNewRankPreference,
		LanguageCode:   placesNewLanguageCode,
		FieldMask:      PlacesNewNearbyFieldMask,
	})
	if err != nil {
		t.Fatalf("Nearby Search (New) (%s at %v,%v): %v", placeType, lat, lng, err)
	}
	places := make([]parityPlace, 0, len(results))
	for _, result := range results {
		place := parityPlace{
			id:          result.ID,
			name:        result.DisplayName.Text,
			status:      result.BusinessStatus,
			lat:         result.Location.Latitude,
			lng:         result.Location.Longitude,
			types:       result.Types,
			primaryType: result.PrimaryType,
		}
		if result.RegularOpeningHours != nil {
			place.hasHours = true
			place.hours = result.RegularOpeningHours.WeekdayDescriptions
		}
		places = append(places, place)
	}
	return places
}
