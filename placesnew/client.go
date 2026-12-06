package placesnew

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the Places API (New) host.
	DefaultBaseURL = "https://places.googleapis.com"

	searchNearbyPath = "/v1/places:searchNearby"

	// maxResponseBytes bounds a successful response body. Twenty places with the
	// fields this module requests stay far below this.
	maxResponseBytes = 8 << 20

	maxRadiusMeters   = 50000
	maxResultCountCap = 20
)

// Options configures a Client.
type Options struct {
	// APIKey is a Google Maps Platform key with Places API (New) enabled. Required.
	APIKey string
	// BaseURL defaults to DefaultBaseURL.
	BaseURL string
	// HTTPClient defaults to a client with a 10 second timeout.
	HTTPClient *http.Client
}

// Client calls Places API (New).
//
// A Client is safe for concurrent use. It never retries: callers decide what a
// failure means.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

// New returns a Client, or an error when no API key is given.
func New(opts Options) (*Client, error) {
	if opts.APIKey == "" {
		return nil, errors.New("placesnew: APIKey is required")
	}
	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{
		apiKey:     opts.APIKey,
		baseURL:    strings.TrimSuffix(baseURL, "/"),
		httpClient: httpClient,
	}, nil
}

// SearchNearby runs one Nearby Search (New). The response is a single page of at
// most MaxResultCount places; the API has no page token.
func (c *Client) SearchNearby(ctx context.Context, req SearchNearbyRequest) ([]Place, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}

	payload, err := json.Marshal(searchNearbyBody{
		IncludedTypes:  req.IncludedTypes,
		MaxResultCount: req.MaxResultCount,
		RankPreference: req.RankPreference,
		LanguageCode:   req.LanguageCode,
		LocationRestriction: locationRestriction{
			Circle: circle{Center: req.Center, Radius: req.RadiusMeters},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("placesnew: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+searchNearbyPath, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("placesnew: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Goog-Api-Key", c.apiKey)
	httpReq.Header.Set("X-Goog-FieldMask", strings.Join(req.FieldMask, ","))

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("placesnew: searchNearby: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// A read failure here still reports the status code, which is the part
		// callers act on.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, newAPIError(resp.StatusCode, body)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("placesnew: searchNearby: read response: %w", err)
	}
	var decoded searchNearbyResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("placesnew: searchNearby: decode response: %w", err)
	}
	return decoded.Places, nil
}

// validate rejects requests Google would reject, before a billable call is made.
func (r SearchNearbyRequest) validate() error {
	if len(r.FieldMask) == 0 {
		return errors.New("placesnew: FieldMask is required")
	}
	for _, field := range r.FieldMask {
		if field == "" || strings.ContainsAny(field, " ,") {
			return fmt.Errorf("placesnew: invalid FieldMask entry %q", field)
		}
	}
	if r.MaxResultCount < 1 || r.MaxResultCount > maxResultCountCap {
		return fmt.Errorf("placesnew: MaxResultCount %d is outside 1..%d", r.MaxResultCount, maxResultCountCap)
	}
	if math.IsNaN(r.RadiusMeters) || r.RadiusMeters <= 0 || r.RadiusMeters > maxRadiusMeters {
		return fmt.Errorf("placesnew: RadiusMeters %v is outside (0, %d]", r.RadiusMeters, maxRadiusMeters)
	}
	return nil
}
