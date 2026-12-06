package placesnew

import (
	"encoding/json"
	"fmt"
)

// maxErrorBodyBytes bounds how much of an error body is read.
const maxErrorBodyBytes = 64 << 10

// APIError is any non-2xx response from Places API (New).
type APIError struct {
	// StatusCode is the HTTP status.
	StatusCode int
	// Status is Google's canonical status, e.g. "INVALID_ARGUMENT" or
	// "PERMISSION_DENIED". Empty when the body was not Google's error JSON.
	Status string
	// Message is Google's explanation. Empty when the body was not Google's error JSON.
	Message string
}

func (e *APIError) Error() string {
	switch {
	case e.Status != "" && e.Message != "":
		return fmt.Sprintf("placesnew: HTTP %d %s: %s", e.StatusCode, e.Status, e.Message)
	case e.Status != "":
		return fmt.Sprintf("placesnew: HTTP %d %s", e.StatusCode, e.Status)
	case e.Message != "":
		return fmt.Sprintf("placesnew: HTTP %d: %s", e.StatusCode, e.Message)
	default:
		return fmt.Sprintf("placesnew: HTTP %d", e.StatusCode)
	}
}

// newAPIError builds an APIError from a response. A body that is not Google's
// error JSON (a proxy's HTML page, an empty body) still yields the status code.
func newAPIError(statusCode int, body []byte) *APIError {
	apiErr := &APIError{StatusCode: statusCode}

	var wire struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &wire); err == nil {
		apiErr.Status = wire.Error.Status
		apiErr.Message = wire.Error.Message
	}
	return apiErr
}
