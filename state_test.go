package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestLocalStateRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	want := localState{
		Favorites: []string{"/subscriptions/one/resourceGroups/rg/providers/type/favorite"},
		Recent:    []string{"/subscriptions/one/resourceGroups/rg/providers/type/recent"},
	}
	if err := saveLocalState(want); err != nil {
		t.Fatal(err)
	}
	got, err := loadLocalState()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	path, err := statePath()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "state.json" {
		t.Fatalf("state path = %q", path)
	}
}

func TestToggleFavoriteIgnoresIDCase(t *testing.T) {
	var state localState
	if !state.toggleFavorite("/Subscriptions/ONE/Resource") {
		t.Fatal("first toggle should add favorite")
	}
	if !state.isFavorite("/subscriptions/one/resource") {
		t.Fatal("favorite lookup should ignore ID case")
	}
	if state.toggleFavorite("/subscriptions/one/resource") {
		t.Fatal("second toggle should remove favorite")
	}
	if len(state.Favorites) != 0 {
		t.Fatalf("favorites = %#v", state.Favorites)
	}
}

func TestRecentResourcesAreDeduplicatedAndCapped(t *testing.T) {
	var state localState
	for i := 0; i < recentLimit+2; i++ {
		state.addRecent(string(rune('a' + i)))
	}
	state.addRecent("c")
	if len(state.Recent) != recentLimit {
		t.Fatalf("recent count = %d, want %d", len(state.Recent), recentLimit)
	}
	if state.Recent[0] != "c" {
		t.Fatalf("most recent = %q, want c", state.Recent[0])
	}
}
