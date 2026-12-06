package main

import (
	"os"
	"testing"

	"github.com/kelseyhightower/envconfig"
)

// The Places API (New) settings live in a nested struct. envconfig prefixes a
// nested field's key with the outer field's name, but also looks a field up under
// its envconfig tag alone, so the documented variable names reach it unprefixed.
// This pins that: deploy/env.production and the README name these two variables.
func TestPlacesNewSettingsAreReadFromTheDocumentedVariables(t *testing.T) {
	t.Setenv("PLACES_NEW_ENABLED", "true")
	t.Setenv("PLACES_NEW_API_KEY", "places-new-key")

	var conf Config
	if err := envconfig.Process("", &conf); err != nil {
		t.Fatalf("envconfig.Process: %v", err)
	}
	if !conf.PlacesNew.Enabled {
		t.Error("PlacesNew.Enabled = false with PLACES_NEW_ENABLED=true")
	}
	if conf.PlacesNew.APIKey != "places-new-key" {
		t.Errorf("PlacesNew.APIKey = %q, want the value of PLACES_NEW_API_KEY", conf.PlacesNew.APIKey)
	}
}

func TestPlacesNewIsOffWhenTheFlagIsUnset(t *testing.T) {
	// t.Setenv registers the restore; the variable itself must be absent.
	t.Setenv("PLACES_NEW_ENABLED", "")
	if err := os.Unsetenv("PLACES_NEW_ENABLED"); err != nil {
		t.Fatalf("os.Unsetenv: %v", err)
	}

	var conf Config
	if err := envconfig.Process("", &conf); err != nil {
		t.Fatalf("envconfig.Process: %v", err)
	}
	if conf.PlacesNew.Enabled {
		t.Error("PlacesNew.Enabled = true with PLACES_NEW_ENABLED unset")
	}
}
