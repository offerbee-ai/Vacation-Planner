package POI

// Places API (New) describes places in a wider type vocabulary than the legacy
// API: "mexican_restaurant", "coffee_shop", "grocery_store". The rest of this
// service, its Redis buckets and OfferBee's reward mapping all key on the legacy
// vocabulary in placeTypeToCategory, so results from the new API are resolved
// back to it here rather than widening that map (see the DO NOT ADD note on
// GetPlaceCategory).

// newTypeAliases maps a Places API (New) type that has no legacy namesake to the
// legacy type that means the same thing.
var newTypeAliases = map[string]LocationType{
	"grocery_store":        LocationTypeSupermarket,
	"coffee_shop":          LocationTypeCafe,
	"fast_food_restaurant": LocationTypeRestaurant,
	"fitness_center":       LocationTypeGym,
	"hair_salon":           LocationTypeHairCare,
	"hotel":                LocationTypeLodging,
}

// legacyTypePriority orders every mapped type for the case where a place's
// primary type says nothing usable and its types set has to decide.
//
// Specific before generic. Lodging and wellness beat eatery (a resort with a
// restaurant is lodging); tourist_attraction is a weak tag many restaurants carry;
// store describes almost every retailer, so it is last.
//
// TestLegacyTypePriorityCoversMappedTypesExactlyOnce keeps this in step with
// placeTypeToCategory.
var legacyTypePriority = []LocationType{
	LocationTypeLodging,
	LocationTypeGym, LocationTypeSpa, LocationTypePharmacy, LocationTypeDrugstore,
	LocationTypeBeautySalon, LocationTypeHairCare,
	LocationTypeGasStation,
	LocationTypeSupermarket, LocationTypeGroceryOrSupermarket, LocationTypeDepartmentStore,
	LocationTypeShoppingMall, LocationTypeConvenienceStore, LocationTypeClothingStore,
	LocationTypeHardwareStore, LocationTypeHomeGoodsStore, LocationTypeElectronicsStore,
	LocationTypeFurnitureStore, LocationTypeBookStore, LocationTypeShoeStore,
	LocationTypeJewelryStore, LocationTypePetStore, LocationTypeBicycleStore,
	LocationTypeFlorist, LocationTypeLiquorStore,
	LocationTypeMuseum, LocationTypeGallery, LocationTypeZoo, LocationTypeAquarium,
	LocationTypeAmusementPark, LocationTypeMovieTheater, LocationTypeStadium,
	LocationTypeBowlingAlley, LocationTypePark,
	LocationTypeRestaurant, LocationTypeCafe, LocationTypeBar, LocationTypeBakery,
	LocationTypeMealTakeaway, LocationTypeMealDelivery, LocationTypeNightClub,
	LocationTypeTouristAttraction,
	LocationTypeStore,
}

// ResolveLegacyLocationType maps a Places API (New) place to one LocationType that
// GetPlaceCategory recognizes, or "" when nothing fits.
//
// Google documents a place's types as an unordered set and says primaryType may
// be missing, so PrimaryLocationType's "first non-umbrella entry" rule cannot be
// used on new responses. Resolution order, first hit wins:
//
//  1. primaryType is itself a mapped type.
//  2. primaryType has an alias in newTypeAliases.
//  3. The highest-ranked entry of legacyTypePriority present in types, where a
//     type with an alias in newTypeAliases counts as that alias.
func ResolveLegacyLocationType(primaryType string, types []string) LocationType {
	if _, mapped := GetPlaceCategory(LocationType(primaryType)); mapped {
		return LocationType(primaryType)
	}
	if alias, ok := newTypeAliases[primaryType]; ok {
		return alias
	}

	present := make(map[LocationType]bool, len(types))
	for _, placeType := range types {
		present[LocationType(placeType)] = true
		// A new-only type stands for its legacy namesake here too: a coffee_shop
		// with no usable primary type is a cafe, not whatever weaker tag it carries.
		if alias, ok := newTypeAliases[placeType]; ok {
			present[alias] = true
		}
	}
	for _, candidate := range legacyTypePriority {
		if present[candidate] {
			return candidate
		}
	}
	return LocationTypeAny
}
