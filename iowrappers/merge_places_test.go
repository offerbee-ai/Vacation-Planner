package iowrappers

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/weihesdlegend/Vacation-planner/POI"
)

// newMergePlacesFixture returns a client on a fresh miniredis and that server's
// address, for tests that need a second, independent connection.
func newMergePlacesFixture(t *testing.T) (*RedisClient, string) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	t.Cleanup(server.Close)
	if err := CreateLogger(); err != nil {
		t.Fatalf("CreateLogger: %v", err)
	}
	redisURL, _ := url.Parse("redis://" + server.Addr())
	return CreateRedisClient(redisURL), server.Addr()
}

// readStoredPlace reads a record back the way the service does.
func readStoredPlace(t *testing.T, r *RedisClient, placeID string) (POI.Place, bool) {
	t.Helper()
	cached, err := r.CachedPlaces(context.Background(), []string{placeID})
	if err != nil {
		t.Fatalf("CachedPlaces: %v", err)
	}
	place, ok := cached[placeID]
	return place, ok
}

func restaurantPlace(id string) POI.Place {
	return POI.Place{
		ID:           id,
		Name:         "Place " + id,
		LocationType: POI.LocationType("restaurant"),
		Status:       POI.Operational,
		Location:     POI.Location{Latitude: 37.4, Longitude: -122.1},
	}
}

// mgetHook lets a test act on the read half of the merge transaction.
type mgetHook struct {
	fail      atomic.Bool
	afterRead func()
	reads     atomic.Int32
}

func (h *mgetHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *mgetHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "mget" {
			return next(ctx, cmd)
		}
		if h.fail.Load() {
			err := errors.New("LOADING Redis is loading the dataset in memory")
			cmd.SetErr(err)
			return err
		}
		err := next(ctx, cmd)
		if h.reads.Add(1) == 1 && h.afterRead != nil {
			h.afterRead()
		}
		return err
	}
}

func (h *mgetHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// A Places API (New) result never carries a photo or a summary. Writing it must
// keep the ones an earlier search stored, and hand the completed record back to
// the caller so the response matches what was stored.
func TestMergePlacesAddGeoLocationsKeepsStoredFieldsTheNewRecordLacks(t *testing.T) {
	r, _ := newMergePlacesFixture(t)
	ctx := context.Background()

	stored := restaurantPlace("p1")
	stored.Photo = POI.PlacePhoto{Reference: "photo-ref", Height: 400, Width: 600}
	stored.Summary = "Neighbourhood taqueria"
	stored.Rating = 4.1
	r.SetPlacesAddGeoLocations(ctx, []POI.Place{stored})

	fresh := restaurantPlace("p1")
	fresh.Rating = 4.6
	places := []POI.Place{fresh, restaurantPlace("p2")}

	if err := r.MergePlacesAddGeoLocations(ctx, places); err != nil {
		t.Fatalf("MergePlacesAddGeoLocations: %v", err)
	}

	got, ok := readStoredPlace(t, r, "p1")
	if !ok {
		t.Fatal("p1 is no longer stored")
	}
	if got.Photo != stored.Photo {
		t.Errorf("stored Photo = %+v, want the earlier photo kept", got.Photo)
	}
	if got.Summary != stored.Summary {
		t.Errorf("stored Summary = %q, want the earlier summary kept", got.Summary)
	}
	if got.Rating != 4.6 {
		t.Errorf("stored Rating = %v, want the fresh 4.6", got.Rating)
	}
	if places[0].Photo != stored.Photo || places[0].Summary != stored.Summary {
		t.Errorf("caller's place = %+v, want it completed from the stored record", places[0])
	}
	if _, ok := readStoredPlace(t, r, "p2"); !ok {
		t.Error("p2, a place with no earlier record, was not stored")
	}
}

// The reviewer's case: Redis fails the lookup but would accept the write. Nothing
// may be written then, or the incomplete record replaces the complete one.
func TestMergePlacesAddGeoLocationsWritesNothingWhenStoredRecordsCannotBeRead(t *testing.T) {
	r, _ := newMergePlacesFixture(t)
	ctx := context.Background()

	stored := restaurantPlace("p1")
	stored.Photo = POI.PlacePhoto{Reference: "photo-ref", Height: 400, Width: 600}
	r.SetPlacesAddGeoLocations(ctx, []POI.Place{stored})

	hook := &mgetHook{}
	hook.fail.Store(true)
	r.Get().AddHook(hook)

	fresh := restaurantPlace("p1")
	fresh.Rating = 4.6
	err := r.MergePlacesAddGeoLocations(ctx, []POI.Place{fresh, restaurantPlace("p2")})
	if err == nil {
		t.Error("err = nil, want the failed read reported")
	}

	hook.fail.Store(false)
	got, ok := readStoredPlace(t, r, "p1")
	if !ok {
		t.Fatal("p1 is no longer stored")
	}
	if got.Photo != stored.Photo {
		t.Errorf("stored Photo = %+v, want the earlier photo: the write went ahead without the read", got.Photo)
	}
	if got.Rating == 4.6 {
		t.Error("p1 was overwritten although its stored record could not be read")
	}
	if _, ok := readStoredPlace(t, r, "p2"); ok {
		t.Error("p2 was written although the read failed")
	}
}

// The read and the write are one transaction: if another search changes a record
// between them, the write is redone against the new record rather than replacing
// it with a merge of the old one.
func TestMergePlacesAddGeoLocationsRedoesTheMergeWhenARecordChangesMidWrite(t *testing.T) {
	r, addr := newMergePlacesFixture(t)
	ctx := context.Background()

	r.SetPlacesAddGeoLocations(ctx, []POI.Place{restaurantPlace("p1")})

	other := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = other.Close() })
	concurrent := restaurantPlace("p1")
	concurrent.Photo = POI.PlacePhoto{Reference: "added-meanwhile", Height: 300, Width: 300}
	concurrentJSON, err := json.Marshal(concurrent)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	hook := &mgetHook{afterRead: func() {
		if err := other.Set(ctx, PlaceDetailsRedisKeyPrefix+"p1", concurrentJSON, 0).Err(); err != nil {
			t.Errorf("concurrent Set: %v", err)
		}
	}}
	r.Get().AddHook(hook)

	fresh := restaurantPlace("p1")
	fresh.Rating = 4.6
	if err := r.MergePlacesAddGeoLocations(ctx, []POI.Place{fresh}); err != nil {
		t.Fatalf("MergePlacesAddGeoLocations: %v", err)
	}

	got, ok := readStoredPlace(t, r, "p1")
	if !ok {
		t.Fatal("p1 is no longer stored")
	}
	if got.Photo != concurrent.Photo {
		t.Errorf("stored Photo = %+v, want the photo written between the read and the write", got.Photo)
	}
	if got.Rating != 4.6 {
		t.Errorf("stored Rating = %v, want the fresh 4.6", got.Rating)
	}
	if reads := hook.reads.Load(); reads != 2 {
		t.Errorf("stored records were read %d times, want 2 (the first attempt and its redo)", reads)
	}
}

// With Places API (New) enabled, a cold search's results go through the merging
// write, and the response carries the completed records.
func TestEnablePlacesNewMakesColdSearchWritesMerge(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	s.searcher = &stubSearchClient{}
	s.mapsClient = &MapsClient{}
	if err := s.EnablePlacesNew(PlacesNewSettings{Enabled: true, APIKey: "k"}); err != nil {
		t.Fatalf("EnablePlacesNew: %v", err)
	}

	stored := restaurantPlace("p1")
	stored.Photo = POI.PlacePhoto{Reference: "photo-ref", Height: 400, Width: 600}
	s.redisClient.SetPlacesAddGeoLocations(ctx, []POI.Place{stored})

	request := &PlaceSearchRequest{PlaceCat: POI.PlaceCategoryEatery, Location: stored.Location}
	served, err := s.persistAndFilterSearchResults(ctx, request, []POI.Place{restaurantPlace("p1")})
	if err != nil {
		t.Fatalf("persistAndFilterSearchResults: %v", err)
	}

	got, ok := readStoredPlace(t, s.redisClient, "p1")
	if !ok {
		t.Fatal("p1 is no longer stored")
	}
	if got.Photo != stored.Photo {
		t.Errorf("stored Photo = %+v, want the earlier photo kept", got.Photo)
	}
	if len(served) != 1 || served[0].Photo != stored.Photo {
		t.Errorf("served = %+v, want p1 completed from the stored record", served)
	}
}

// foundPlacesSearchClient is a provider whose nearby search always finds places.
type foundPlacesSearchClient struct {
	stubSearchClient
	places []POI.Place
}

func (s *foundPlacesSearchClient) NearbySearch(context.Context, *PlaceSearchRequest) ([]POI.Place, error) {
	s.nearbySearchCalls++
	return append([]POI.Place(nil), s.places...), nil
}

// A cell is stamped fresh so later requests are served from the cache. If the
// results never reached the cache, a stamp would serve an empty or stale bucket
// for the whole refresh window, so the cell stays unstamped and the next request
// searches again. The places already paid for are still served.
func TestNearbySearchLeavesTheCellUnstampedWhenTheMergedWriteFails(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := &foundPlacesSearchClient{places: []POI.Place{restaurantPlace("p1")}}
	s.searcher = provider
	s.mergeOnWrite = true

	hook := &mgetHook{}
	hook.fail.Store(true)
	s.redisClient.Get().AddHook(hook)

	newRequest := func() *PlaceSearchRequest {
		return &PlaceSearchRequest{
			PlaceCat: POI.PlaceCategoryEatery,
			Location: POI.Location{City: "Testville", Latitude: 37.4, Longitude: -122.1},
			Radius:   2000,
		}
	}

	served, err := s.NearbySearch(ctx, newRequest())
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(served) != 1 || served[0].ID != "p1" {
		t.Errorf("served = %+v, want the place the search found", served)
	}
	if _, miss := s.redisClient.GetMapsLastSearchTime(ctx, 37.4, -122.1, POI.PlaceCategoryEatery, newRequest().PriceLevel); miss == nil {
		t.Error("the cell was stamped fresh although its places were not written")
	}

	hook.fail.Store(false)
	if _, err := s.NearbySearch(ctx, newRequest()); err != nil {
		t.Fatalf("second NearbySearch: %v", err)
	}
	if provider.nearbySearchCalls != 2 {
		t.Errorf("provider searched %d times, want 2: the unstamped cell must be searched again", provider.nearbySearchCalls)
	}
	if _, ok := readStoredPlace(t, s.redisClient, "p1"); !ok {
		t.Error("p1 was not stored by the retried search")
	}

	served, err = s.NearbySearch(ctx, newRequest())
	if err != nil {
		t.Fatalf("third NearbySearch: %v", err)
	}
	if provider.nearbySearchCalls != 2 {
		t.Errorf("provider searched %d times, want 2: a stored and stamped cell is served from the cache", provider.nearbySearchCalls)
	}
	if len(served) != 1 || served[0].ID != "p1" {
		t.Errorf("served from cache = %+v, want p1", served)
	}
}

// inCategoryBucket reports whether a place is a member of a category's geo bucket.
func inCategoryBucket(t *testing.T, r *RedisClient, category POI.PlaceCategory, placeID string) bool {
	t.Helper()
	err := r.Get().ZScore(context.Background(), POI.EncodeNearbySearchRedisKey(category), placeID).Err()
	if errors.Is(err, redis.Nil) {
		return false
	}
	if err != nil {
		t.Fatalf("ZScore: %v", err)
	}
	return true
}

// A place has one record, so it belongs to one category. When a search reports a
// place under a different category than the one it was filed under — a hotel an
// earlier restaurant search stamped as a restaurant — the write must also take it
// out of its former bucket. A read trusts the bucket: left there, the hotel would
// keep being served as an eatery.
func TestMergePlacesAddGeoLocationsMovesAPlaceWhoseCategoryChanged(t *testing.T) {
	r, _ := newMergePlacesFixture(t)
	ctx := context.Background()

	filedAsEatery := restaurantPlace("hotel")
	r.SetPlacesAddGeoLocations(ctx, []POI.Place{filedAsEatery})
	if !inCategoryBucket(t, r, POI.PlaceCategoryEatery, "hotel") {
		t.Fatal("setup: the hotel is not in the Eatery bucket")
	}

	hotel := restaurantPlace("hotel")
	hotel.LocationType = POI.LocationTypeLodging
	hotel.Types = []string{"lodging", "restaurant"}
	if err := r.MergePlacesAddGeoLocations(ctx, []POI.Place{hotel}); err != nil {
		t.Fatalf("MergePlacesAddGeoLocations: %v", err)
	}

	if !inCategoryBucket(t, r, POI.PlaceCategoryLodging, "hotel") {
		t.Error("the hotel was not filed under Lodging")
	}
	if inCategoryBucket(t, r, POI.PlaceCategoryEatery, "hotel") {
		t.Error("the hotel is still in the Eatery bucket")
	}

	eateries, err := r.NearbySearch(ctx, &PlaceSearchRequest{
		PlaceCat: POI.PlaceCategoryEatery, Location: hotel.Location, Radius: 2000, MinNumResults: 5,
	})
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if len(eateries) != 0 {
		t.Errorf("an Eatery read served %v, want nothing: the only place nearby is a hotel", placeIDs(eateries))
	}
}

// The legacy client stamps a place with the type it searched for, not the place's
// own type. That stamp is no evidence the place left its real category, so such a
// write must not take it out of another bucket: a restaurant search that matches a
// hotel would otherwise remove the hotel from Lodging.
func TestMergePlacesAddGeoLocationsKeepsOtherBucketsForASearchedTypeStamp(t *testing.T) {
	r, _ := newMergePlacesFixture(t)
	ctx := context.Background()

	hotel := restaurantPlace("hotel")
	hotel.LocationType = POI.LocationTypeLodging
	hotel.Types = []string{"lodging", "restaurant"}
	r.SetPlacesAddGeoLocations(ctx, []POI.Place{hotel})

	stampedByRestaurantSearch := restaurantPlace("hotel")
	stampedByRestaurantSearch.Types = []string{"lodging", "restaurant"}
	if err := r.MergePlacesAddGeoLocations(ctx, []POI.Place{stampedByRestaurantSearch}); err != nil {
		t.Fatalf("MergePlacesAddGeoLocations: %v", err)
	}

	if !inCategoryBucket(t, r, POI.PlaceCategoryLodging, "hotel") {
		t.Error("the hotel was removed from Lodging by a restaurant search's stamp")
	}
}
