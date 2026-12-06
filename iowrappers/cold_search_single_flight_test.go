package iowrappers

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weihesdlegend/Vacation-planner/POI"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// gatedSearchClient is a provider whose nearby searches stay in flight until the
// test releases them, so a second request can arrive while the first is searching.
type gatedSearchClient struct {
	stubSearchClient
	places  []POI.Place
	calls   atomic.Int32
	started chan struct{} // receives once for every search that began
	release chan struct{} // closed to let the searches in flight finish
	// failFirst makes the first search fail once it is released.
	failFirst bool
}

func newGatedSearchClient(places ...POI.Place) *gatedSearchClient {
	return &gatedSearchClient{
		places:  places,
		started: make(chan struct{}, 8),
		release: make(chan struct{}),
	}
}

func (g *gatedSearchClient) NearbySearch(ctx context.Context, _ *PlaceSearchRequest) ([]POI.Place, error) {
	call := g.calls.Add(1)
	g.started <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if g.failFirst && call == 1 {
		return nil, errors.New("provider unavailable")
	}
	return append([]POI.Place(nil), g.places...), nil
}

type searchOutcome struct {
	places []POI.Place
	err    error
}

func startNearbySearch(ctx context.Context, s *PoiSearcher, request *PlaceSearchRequest) <-chan searchOutcome {
	done := make(chan searchOutcome, 1)
	go func() {
		places, err := s.NearbySearch(ctx, request)
		done <- searchOutcome{places: places, err: err}
	}()
	return done
}

func awaitSearchStart(t *testing.T, provider *gatedSearchClient) {
	t.Helper()
	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider search never started")
	}
}

func awaitOutcome(t *testing.T, done <-chan searchOutcome) searchOutcome {
	t.Helper()
	select {
	case outcome := <-done:
		return outcome
	case <-time.After(5 * time.Second):
		t.Fatal("NearbySearch never returned")
		return searchOutcome{}
	}
}

// secondSearchWindow is how long a test gives a second request to reach the
// provider before deciding it did not. A request that has not got that far is
// served from the cache once the first search lands, so a slow machine can only
// make these tests pass, never fail.
const secondSearchWindow = 300 * time.Millisecond

func eateryRequestWithin(radius uint) *PlaceSearchRequest {
	return &PlaceSearchRequest{
		PlaceCat: POI.PlaceCategoryEatery,
		Location: POI.Location{City: "Testville", Latitude: 37.4, Longitude: -122.1},
		Radius:   radius,
	}
}

// Two requests for the same stale cell and category that overlap must cost one
// provider search. Production saw the second arrive 160 ms into the first and
// repeat every search still in flight: 23 Places API calls bought twice.
func TestConcurrentColdSearchesForOneCellSearchTheProviderOnce(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := newGatedSearchClient(restaurantPlace("diner"))
	s.searcher = provider

	first := startNearbySearch(ctx, s, eateryRequestWithin(2000))
	awaitSearchStart(t, provider)
	second := startNearbySearch(ctx, s, eateryRequestWithin(2000))

	select {
	case <-provider.started:
		t.Fatal("the second request searched the provider while the first search for the same cell was in flight")
	case <-time.After(secondSearchWindow):
	}
	close(provider.release)

	for name, done := range map[string]<-chan searchOutcome{"first": first, "second": second} {
		outcome := awaitOutcome(t, done)
		if outcome.err != nil {
			t.Fatalf("%s NearbySearch: %v", name, outcome.err)
		}
		if got, want := placeIDs(outcome.places), []string{"diner"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s request served %v, want %v", name, got, want)
		}
	}
	if got := provider.calls.Load(); got != 1 {
		t.Errorf("provider searched %d times, want 1", got)
	}
}

// The request that waited is answered from the cache with its own radius, not
// handed the other request's result: a 300 m dwell scan must not receive what an
// 8 km Best card scan found.
func TestAWaitingColdSearchIsAnsweredForItsOwnRadius(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	near := restaurantPlace("near")
	far := restaurantPlace("far")
	far.Location = POI.Location{Latitude: 37.44, Longitude: -122.1} // about 4.4 km north
	provider := newGatedSearchClient(near, far)
	s.searcher = provider

	wide := startNearbySearch(ctx, s, eateryRequestWithin(8000))
	awaitSearchStart(t, provider)
	narrow := startNearbySearch(ctx, s, eateryRequestWithin(300))
	time.Sleep(secondSearchWindow)
	close(provider.release)

	if outcome := awaitOutcome(t, wide); outcome.err != nil {
		t.Fatalf("wide NearbySearch: %v", outcome.err)
	}
	outcome := awaitOutcome(t, narrow)
	if outcome.err != nil {
		t.Fatalf("narrow NearbySearch: %v", outcome.err)
	}
	if got, want := placeIDs(outcome.places), []string{"near"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the 300 m request served %v, want %v", got, want)
	}
	if got := provider.calls.Load(); got != 1 {
		t.Errorf("provider searched %d times, want 1", got)
	}
}

// When the search a request waited for fails, nothing reached the cache and the
// cell is still stale, so the waiting request searches for itself rather than
// answering empty or repeating the other request's error.
func TestAWaitingColdSearchSearchesItselfWhenTheFirstFails(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := newGatedSearchClient(restaurantPlace("diner"))
	provider.failFirst = true
	s.searcher = provider

	first := startNearbySearch(ctx, s, eateryRequestWithin(2000))
	awaitSearchStart(t, provider)
	second := startNearbySearch(ctx, s, eateryRequestWithin(2000))
	time.Sleep(secondSearchWindow)
	close(provider.release)

	if outcome := awaitOutcome(t, first); outcome.err == nil {
		t.Fatal("the first request succeeded although its provider search failed")
	}
	outcome := awaitOutcome(t, second)
	if outcome.err != nil {
		t.Fatalf("second NearbySearch: %v", outcome.err)
	}
	if got, want := placeIDs(outcome.places), []string{"diner"}; !reflect.DeepEqual(got, want) {
		t.Errorf("second request served %v, want %v", got, want)
	}
	if got := provider.calls.Load(); got != 2 {
		t.Errorf("provider searched %d times, want 2: one failed, one for the request that waited", got)
	}
}

// Only searches that would stamp the same freshness marker wait for each other.
// Best card asks for five categories at once; one must not queue behind another.
func TestColdSearchesForDifferentCategoriesRunTogether(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := newGatedSearchClient(restaurantPlace("diner"))
	s.searcher = provider

	eatery := startNearbySearch(ctx, s, eateryRequestWithin(2000))
	awaitSearchStart(t, provider)
	lodgingRequest := eateryRequestWithin(2000)
	lodgingRequest.PlaceCat = POI.PlaceCategoryLodging
	lodging := startNearbySearch(ctx, s, lodgingRequest)

	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the Lodging search waited for the Eatery search of the same cell")
	}
	close(provider.release)

	for name, done := range map[string]<-chan searchOutcome{"eatery": eatery, "lodging": lodging} {
		if outcome := awaitOutcome(t, done); outcome.err != nil {
			t.Fatalf("%s NearbySearch: %v", name, outcome.err)
		}
	}
}

// A request whose caller gave up while it waited stops waiting.
func TestAWaitingColdSearchStopsWhenItsRequestIsCancelled(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := newGatedSearchClient(restaurantPlace("diner"))
	s.searcher = provider

	first := startNearbySearch(ctx, s, eateryRequestWithin(2000))
	awaitSearchStart(t, provider)
	waitingCtx, cancel := context.WithCancel(ctx)
	second := startNearbySearch(waitingCtx, s, eateryRequestWithin(2000))
	time.Sleep(secondSearchWindow)
	cancel()

	outcome := awaitOutcome(t, second)
	if !errors.Is(outcome.err, context.Canceled) {
		t.Errorf("cancelled waiting request returned err = %v, want context.Canceled", outcome.err)
	}
	close(provider.release)
	if outcome := awaitOutcome(t, first); outcome.err != nil {
		t.Fatalf("first NearbySearch: %v", outcome.err)
	}
	if got := provider.calls.Load(); got != 1 {
		t.Errorf("provider searched %d times, want 1", got)
	}
}

// afterFirstCacheLookup runs fn once, right after the first cache lookup NearbySearch
// logs: the moment a request has decided its cell is stale and not yet asked for
// the search lock. The lookup's own log line is the only seam at that point.
func afterFirstCacheLookup(t *testing.T, fn func()) {
	t.Helper()
	original := Logger
	t.Cleanup(func() { Logger = original })
	var lookups atomic.Int32
	Logger = original.Desugar().WithOptions(zap.Hooks(func(entry zapcore.Entry) error {
		if strings.Contains(entry.Message, "redis lookup") && lookups.Add(1) == 1 {
			fn()
		}
		return nil
	})).Sugar()
}

// A request can read the marker as stale and then lose the processor until
// another request's search has finished and let go of the lock. It never waits,
// yet the cell was searched and stamped under it: it must look at the cache
// again instead of searching on the strength of what it read before.
func TestAColdSearchThatReadStaleBeforeAnotherFinishedSearchesNoMore(t *testing.T) {
	s, ctx := newAddSearchedPlaceFixture(t)
	provider := &foundPlacesSearchClient{places: []POI.Place{restaurantPlace("diner")}}
	s.searcher = provider

	afterFirstCacheLookup(t, func() {
		// The whole of another request, between this one's stale read and its lock.
		if _, err := s.NearbySearch(ctx, eateryRequestWithin(2000)); err != nil {
			t.Errorf("interleaved NearbySearch: %v", err)
		}
	})

	places, err := s.NearbySearch(ctx, eateryRequestWithin(2000))
	if err != nil {
		t.Fatalf("NearbySearch: %v", err)
	}
	if got, want := placeIDs(places), []string{"diner"}; !reflect.DeepEqual(got, want) {
		t.Errorf("served %v, want %v", got, want)
	}
	if provider.nearbySearchCalls != 1 {
		t.Errorf("provider searched %d times, want 1: the cell was already searched and stamped when this request took the lock", provider.nearbySearchCalls)
	}
}
