package POI

import "testing"

func TestResolveLegacyLocationType(t *testing.T) {
	cases := []struct {
		name, primary string
		types         []string
		want          LocationType
	}{
		{"mapped primary wins", "supermarket", []string{"restaurant", "supermarket", "store"}, LocationTypeSupermarket},
		{"new-only restaurant subtype", "mexican_restaurant", []string{"mexican_restaurant", "restaurant", "food", "point_of_interest", "establishment"}, LocationTypeRestaurant},
		{"alias", "grocery_store", []string{"grocery_store", "food_store", "store"}, LocationTypeSupermarket},
		{"alias beats types walk", "coffee_shop", []string{"store", "coffee_shop"}, LocationTypeCafe},
		{"store is last resort", "sandwich_shop", []string{"store", "sandwich_shop", "restaurant"}, LocationTypeRestaurant},
		{"lodging beats eatery", "resort_hotel", []string{"restaurant", "resort_hotel", "lodging"}, LocationTypeLodging},
		{"missing primary", "", []string{"point_of_interest", "bakery", "store"}, LocationTypeBakery},
		{"order of types is irrelevant", "", []string{"store", "bakery"}, LocationTypeBakery},
		{"missing primary, alias in types", "", []string{"store", "coffee_shop", "food"}, LocationTypeCafe},
		{"missing primary, alias is the only match", "", []string{"point_of_interest", "fitness_center"}, LocationTypeGym},
		{"unmapped primary, alias in types", "donut_shop", []string{"donut_shop", "coffee_shop", "store"}, LocationTypeCafe},
		{"aliases rank like the type they stand for", "", []string{"fast_food_restaurant", "hotel"}, LocationTypeLodging},
		{"nothing mapped", "car_wash", []string{"car_wash", "point_of_interest"}, LocationType("")},
		{"empty", "", nil, LocationType("")},
	}
	for _, c := range cases {
		if got := ResolveLegacyLocationType(c.primary, c.types); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Every mapped type appears exactly once in the priority list, so adding a type to
// placeTypeToCategory forces a decision about where it ranks.
func TestLegacyTypePriorityCoversMappedTypesExactlyOnce(t *testing.T) {
	seen := make(map[LocationType]int, len(legacyTypePriority))
	for _, locationType := range legacyTypePriority {
		seen[locationType]++
		if _, mapped := GetPlaceCategory(locationType); !mapped {
			t.Errorf("legacyTypePriority holds %q, which GetPlaceCategory does not map", locationType)
		}
	}
	for locationType, count := range seen {
		if count != 1 {
			t.Errorf("legacyTypePriority lists %q %d times, want once", locationType, count)
		}
	}
	for _, locationType := range MappedLocationTypes() {
		if seen[locationType] == 0 {
			t.Errorf("mapped type %q is missing from legacyTypePriority: decide where it ranks", locationType)
		}
	}
}

// Every alias target is a mapped type, and no alias key is itself mapped
// (a mapped key would be dead: rule 1 returns first).
func TestNewTypeAliasesAreValid(t *testing.T) {
	if len(newTypeAliases) == 0 {
		t.Fatal("newTypeAliases is empty")
	}
	for newType, legacyType := range newTypeAliases {
		if _, mapped := GetPlaceCategory(legacyType); !mapped {
			t.Errorf("alias %q -> %q: target is not a mapped type", newType, legacyType)
		}
		if _, mapped := GetPlaceCategory(LocationType(newType)); mapped {
			t.Errorf("alias key %q is itself a mapped type, so the alias can never apply", newType)
		}
	}
}

// Every searched type is usable as an includedTypes value. The list is the 24 types
// checked against Google's Table A on 2026-12-04; adding a type to GetPlaceTypes
// fails here until it is checked and added.
func TestSearchedTypesAreTableATypes(t *testing.T) {
	verifiedTableA := map[LocationType]bool{
		"park": true, "amusement_park": true, "art_gallery": true, "museum": true,
		"movie_theater": true, "bowling_alley": true, "zoo": true, "aquarium": true,
		"stadium": true, "tourist_attraction": true,
		"cafe": true, "restaurant": true, "bar": true, "bakery": true, "meal_takeaway": true,
		"shopping_mall": true, "department_store": true, "supermarket": true,
		"clothing_store": true, "store": true,
		"lodging": true,
		"gym":     true, "spa": true, "pharmacy": true,
	}
	searched := 0
	for _, category := range AllPlaceCategories {
		for _, locationType := range GetPlaceTypes(category) {
			searched++
			if !verifiedTableA[locationType] {
				t.Errorf("%s searches %q, which has not been verified as a Places API (New) Table A type", category, locationType)
			}
		}
	}
	if searched != len(verifiedTableA) {
		t.Errorf("searched types = %d, verified set = %d: keep the two in step", searched, len(verifiedTableA))
	}
}

// Grouping decides how many calls a search makes, never what it covers: the groups of
// a category hold exactly the types GetPlaceTypes lists, each once.
func TestPlaceTypeGroupsCoverEverySearchedTypeOnce(t *testing.T) {
	for _, category := range AllPlaceCategories {
		grouped := make(map[LocationType]int)
		for _, group := range GetPlaceTypeGroups(category) {
			if len(group) == 0 {
				t.Errorf("%s has an empty group, which would search every type", category)
			}
			for _, locationType := range group {
				grouped[locationType]++
			}
		}
		searched := GetPlaceTypes(category)
		for _, locationType := range searched {
			if grouped[locationType] != 1 {
				t.Errorf("%s: %q is in %d groups, want 1", category, locationType, grouped[locationType])
			}
		}
		if len(grouped) != len(searched) {
			t.Errorf("%s groups %d types, GetPlaceTypes lists %d", category, len(grouped), len(searched))
		}
	}
}

// OfferBee asks for every category at once, so the total is what one scan of a new area
// costs. Google gives 1,000 of these calls a month free; raising this number is a spend
// decision, not a detail.
func TestPlaceTypeGroupsBoundTheCostOfAScan(t *testing.T) {
	calls := 0
	for _, category := range AllPlaceCategories {
		calls += len(GetPlaceTypeGroups(category))
	}
	if calls != 17 {
		t.Errorf("a scan of every category makes %d Nearby Search calls, want 17", calls)
	}
}

// A shared request returns 20 places for all its types, so only Visit trades depth for
// cost. The categories people shop and eat in keep a full page per type.
func TestOnlyVisitSharesRequestsBetweenTypes(t *testing.T) {
	for _, category := range AllPlaceCategories {
		shared := len(GetPlaceTypeGroups(category)) < len(GetPlaceTypes(category))
		if shared != (category == PlaceCategoryVisit) {
			t.Errorf("%s shares requests between types = %v", category, shared)
		}
	}
}
