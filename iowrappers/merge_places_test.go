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
	served := s.persistAndFilterSearchResults(ctx, request, []POI.Place{restaurantPlace("p1")})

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
