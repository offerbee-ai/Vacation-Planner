package placesnew

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func validRequest() SearchNearbyRequest {
	return SearchNearbyRequest{
		IncludedTypes:  []string{"restaurant"},
		Center:         LatLng{Latitude: 37.7879, Longitude: -122.4075},
		RadiusMeters:   8000,
		MaxResultCount: 20,
		RankPreference: "POPULARITY",
		LanguageCode:   "en",
		FieldMask:      []string{"places.id", "places.displayName"},
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := New(Options{APIKey: "k", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func TestSearchNearbySendsDocumentedRequest(t *testing.T) {
	type wireBody struct {
		IncludedTypes       []string `json:"includedTypes"`
		MaxResultCount      int      `json:"maxResultCount"`
		RankPreference      string   `json:"rankPreference"`
		LanguageCode        string   `json:"languageCode"`
		LocationRestriction struct {
			Circle struct {
				Center LatLng  `json:"center"`
				Radius float64 `json:"radius"`
			} `json:"circle"`
		} `json:"locationRestriction"`
	}

	var (
		method, path, apiKey, fieldMask, contentType string
		body                                         wireBody
	)
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		apiKey = r.Header.Get("X-Goog-Api-Key")
		fieldMask = r.Header.Get("X-Goog-FieldMask")
		contentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		_, _ = w.Write([]byte(`{}`))
	})

	if _, err := client.SearchNearby(context.Background(), validRequest()); err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}

	if method != http.MethodPost {
		t.Errorf("method = %q, want POST", method)
	}
	if path != "/v1/places:searchNearby" {
		t.Errorf("path = %q, want /v1/places:searchNearby", path)
	}
	if apiKey != "k" {
		t.Errorf("X-Goog-Api-Key = %q, want k", apiKey)
	}
	if fieldMask != "places.id,places.displayName" {
		t.Errorf("X-Goog-FieldMask = %q, want places.id,places.displayName", fieldMask)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	if len(body.IncludedTypes) != 1 || body.IncludedTypes[0] != "restaurant" {
		t.Errorf("includedTypes = %v, want [restaurant]", body.IncludedTypes)
	}
	if body.MaxResultCount != 20 {
		t.Errorf("maxResultCount = %d, want 20", body.MaxResultCount)
	}
	if body.RankPreference != "POPULARITY" {
		t.Errorf("rankPreference = %q, want POPULARITY", body.RankPreference)
	}
	if body.LanguageCode != "en" {
		t.Errorf("languageCode = %q, want en", body.LanguageCode)
	}
	if got := body.LocationRestriction.Circle.Center; got != (LatLng{Latitude: 37.7879, Longitude: -122.4075}) {
		t.Errorf("circle.center = %+v, want {37.7879 -122.4075}", got)
	}
	if got := body.LocationRestriction.Circle.Radius; got != 8000 {
		t.Errorf("circle.radius = %v, want 8000", got)
	}
}

func TestSearchNearbyDecodesPlaces(t *testing.T) {
	const response = `{"places":[{
		"id":"ChIJ123",
		"displayName":{"text":"Tacos El Primo","languageCode":"en"},
		"location":{"latitude":37.79,"longitude":-122.41},
		"types":["mexican_restaurant","restaurant","food"],
		"primaryType":"mexican_restaurant",
		"businessStatus":"OPERATIONAL",
		"formattedAddress":"1 Main St, San Francisco, CA 94105, USA",
		"adrFormatAddress":"<span class=\"street-address\">1 Main St</span>",
		"googleMapsUri":"https://maps.google.com/?cid=1",
		"rating":4.5,
		"userRatingCount":321,
		"priceLevel":"PRICE_LEVEL_MODERATE",
		"regularOpeningHours":{"weekdayDescriptions":[
			"Monday: 9:00 AM – 5:00 PM","Tuesday: 9:00 AM – 5:00 PM","Wednesday: 9:00 AM – 5:00 PM",
			"Thursday: 9:00 AM – 5:00 PM","Friday: 9:00 AM – 5:00 PM","Saturday: Closed","Sunday: Closed"]}
	}]}`
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(response))
	})

	places, err := client.SearchNearby(context.Background(), validRequest())
	if err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	if len(places) != 1 {
		t.Fatalf("len(places) = %d, want 1", len(places))
	}
	p := places[0]
	if p.ID != "ChIJ123" {
		t.Errorf("ID = %q", p.ID)
	}
	if p.DisplayName.Text != "Tacos El Primo" || p.DisplayName.LanguageCode != "en" {
		t.Errorf("DisplayName = %+v", p.DisplayName)
	}
	if p.Location != (LatLng{Latitude: 37.79, Longitude: -122.41}) {
		t.Errorf("Location = %+v", p.Location)
	}
	if len(p.Types) != 3 || p.Types[0] != "mexican_restaurant" || p.Types[2] != "food" {
		t.Errorf("Types = %v", p.Types)
	}
	if p.PrimaryType != "mexican_restaurant" {
		t.Errorf("PrimaryType = %q", p.PrimaryType)
	}
	if p.BusinessStatus != "OPERATIONAL" {
		t.Errorf("BusinessStatus = %q", p.BusinessStatus)
	}
	if p.FormattedAddress != "1 Main St, San Francisco, CA 94105, USA" {
		t.Errorf("FormattedAddress = %q", p.FormattedAddress)
	}
	if p.AdrFormatAddress != `<span class="street-address">1 Main St</span>` {
		t.Errorf("AdrFormatAddress = %q", p.AdrFormatAddress)
	}
	if p.GoogleMapsURI != "https://maps.google.com/?cid=1" {
		t.Errorf("GoogleMapsURI = %q", p.GoogleMapsURI)
	}
	if p.Rating != 4.5 {
		t.Errorf("Rating = %v", p.Rating)
	}
	if p.UserRatingCount != 321 {
		t.Errorf("UserRatingCount = %d", p.UserRatingCount)
	}
	if p.PriceLevel != "PRICE_LEVEL_MODERATE" {
		t.Errorf("PriceLevel = %q", p.PriceLevel)
	}
	if p.RegularOpeningHours == nil || len(p.RegularOpeningHours.WeekdayDescriptions) != 7 {
		t.Fatalf("RegularOpeningHours = %+v", p.RegularOpeningHours)
	}
	if p.RegularOpeningHours.WeekdayDescriptions[6] != "Sunday: Closed" {
		t.Errorf("WeekdayDescriptions[6] = %q", p.RegularOpeningHours.WeekdayDescriptions[6])
	}
}

func TestSearchNearbyMissingPlacesKeyIsEmpty(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})

	places, err := client.SearchNearby(context.Background(), validRequest())
	if err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	if len(places) != 0 {
		t.Errorf("len(places) = %d, want 0", len(places))
	}
}

func TestSearchNearbyErrorBodyBecomesAPIError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Places API (New) has not been used in project 1","status":"PERMISSION_DENIED"}}`))
	})

	places, err := client.SearchNearby(context.Background(), validRequest())
	if places != nil {
		t.Errorf("places = %v, want nil", places)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusForbidden {
		t.Errorf("StatusCode = %d, want 403", apiErr.StatusCode)
	}
	if apiErr.Status != "PERMISSION_DENIED" {
		t.Errorf("Status = %q, want PERMISSION_DENIED", apiErr.Status)
	}
	if apiErr.Message != "Places API (New) has not been used in project 1" {
		t.Errorf("Message = %q", apiErr.Message)
	}
}

func TestSearchNearbyNonJSONErrorBodyStillAPIError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`<html>bad gateway</html>`))
	})

	_, err := client.SearchNearby(context.Background(), validRequest())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Errorf("StatusCode = %d, want 502", apiErr.StatusCode)
	}
}

func TestSearchNearbyRejectsInvalidRequestBeforeSending(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*SearchNearbyRequest)
	}{
		{"empty field mask", func(r *SearchNearbyRequest) { r.FieldMask = nil }},
		{"max result count 0", func(r *SearchNearbyRequest) { r.MaxResultCount = 0 }},
		{"max result count 21", func(r *SearchNearbyRequest) { r.MaxResultCount = 21 }},
		{"radius 0", func(r *SearchNearbyRequest) { r.RadiusMeters = 0 }},
		{"radius 50001", func(r *SearchNearbyRequest) { r.RadiusMeters = 50001 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			called := false
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				called = true
				_, _ = w.Write([]byte(`{}`))
			})
			req := validRequest()
			c.mutate(&req)

			if _, err := client.SearchNearby(context.Background(), req); err == nil {
				t.Error("err = nil, want a validation error")
			}
			if called {
				t.Error("the server was called for an invalid request")
			}
		})
	}
}

func TestNewRequiresAPIKey(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Error("New with an empty APIKey: err = nil, want an error")
	}
}
