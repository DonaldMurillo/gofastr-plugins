// Package registry defines and validates the curated plugin index schema (plugins.json).
package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

type Index struct {
	RegistryVersion string    `json:"registryVersion"`
	Comment         string    `json:"$comment,omitempty"`
	Description     string    `json:"description"`
	Framework       Framework `json:"framework"`
	Plugins         []Plugin  `json:"plugins"`
	Release         *Release  `json:"release,omitempty"`
}

type Release struct {
	Tag       string `json:"tag"`
	Commit    string `json:"commit"`
	Published string `json:"published"`
	Source    string `json:"source"`
}

type Framework struct {
	Name       string `json:"name"`
	ModulePath string `json:"modulePath"`
	Note       string `json:"note,omitempty"`
}

type Plugin struct {
	Name                 string   `json:"name"`
	ModulePath           string   `json:"modulePath"`
	Version              string   `json:"version"`
	Description          string   `json:"description"`
	Isolation            string   `json:"isolation"`
	Trusted              bool     `json:"trusted,omitempty"`
	Sandbox              []string `json:"sandbox,omitempty"`
	Capabilities         []string `json:"capabilities"`
	OptionalCapabilities []string `json:"optionalCapabilities,omitempty"`
	CSP                  []string `json:"csp,omitempty"`
	FrameworkCompat      string   `json:"frameworkCompat"`
	RoutePrefix          string   `json:"routePrefix"`
	Entry                string   `json:"entry"`
	Schema               string   `json:"schema"`
	MinHeight            string   `json:"minHeight"`
	Docs                 string   `json:"docs"`
}

func load(path string) (Index, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return Index{}, fmt.Errorf("registry: reading index: %w", err)
	}
	idx, err := ParseIndex(src)
	if err != nil {
		return Index{}, fmt.Errorf("registry: parsing %s: %w", path, err)
	}
	return idx, nil
}

func ParseIndex(src []byte) (Index, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	var idx Index
	if err := dec.Decode(&idx); err != nil {
		return Index{}, err
	}
	return idx, nil
}
