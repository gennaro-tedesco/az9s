package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const recentLimit = 10

type localState struct {
	Favorites []string `json:"favorites,omitempty"`
	Recent    []string `json:"recent,omitempty"`
}

func statePath() (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "state.json"), nil
}

func loadLocalState() (localState, error) {
	var state localState
	path, err := statePath()
	if err != nil {
		return state, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	return state, nil
}

func saveLocalState(state localState) error {
	path, err := statePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func resourceID(id string) string {
	return strings.ToLower(id)
}

func (s localState) isFavorite(id string) bool {
	id = resourceID(id)
	return slices.ContainsFunc(s.Favorites, func(saved string) bool {
		return resourceID(saved) == id
	})
}

func (s *localState) toggleFavorite(id string) bool {
	if s.isFavorite(id) {
		s.Favorites = slices.DeleteFunc(s.Favorites, func(saved string) bool {
			return resourceID(saved) == resourceID(id)
		})
		return false
	}
	s.Favorites = append(s.Favorites, id)
	return true
}

func (s *localState) addRecent(id string) {
	s.Recent = slices.DeleteFunc(s.Recent, func(saved string) bool {
		return resourceID(saved) == resourceID(id)
	})
	s.Recent = append([]string{id}, s.Recent...)
	if len(s.Recent) > recentLimit {
		s.Recent = s.Recent[:recentLimit]
	}
}
