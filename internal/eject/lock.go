package eject

import (
	"encoding/json"
	"fmt"
	"os"
)

const (
	LockFileName = "gofastr-plugins.json"
	LockVersion  = "1"
)

type Lock struct {
	Version string                 `json:"version"`
	Source  string                 `json:"source"`
	Dir     string                 `json:"dir"`
	Plugins map[string]*LockPlugin `json:"plugins"`
}

type LockPlugin struct {
	Version     string                 `json:"version"`
	EjectedFrom string                 `json:"ejectedFrom"`
	EjectedAt   string                 `json:"ejectedAt"`
	Dir         string                 `json:"dir"`
	WithTests   bool                   `json:"withTests"`
	WithJS      bool                   `json:"withJS"`
	Files       map[string]*FileHashes `json:"files"`
}

type FileHashes struct {
	Upstream string `json:"upstream"`
	Vendored string `json:"vendored"`
}

func LoadLock(path string) (*Lock, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Lock{Version: LockVersion, Plugins: map[string]*LockPlugin{}}, nil
		}
		return nil, fmt.Errorf("eject: reading lock %s: %w", path, err)
	}
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("eject: parsing lock %s: %w", path, err)
	}
	if l.Plugins == nil {
		l.Plugins = map[string]*LockPlugin{}
	}
	if l.Version == "" {
		l.Version = LockVersion
	}
	return &l, nil
}

func SaveLock(path string, l *Lock) error {
	if l.Plugins == nil {
		l.Plugins = map[string]*LockPlugin{}
	}
	for _, p := range l.Plugins {
		if p.Files == nil {
			p.Files = map[string]*FileHashes{}
		}
	}
	out, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("eject: marshalling lock: %w", err)
	}
	return writeAtomic(path, append(out, '\n'), 0o644, ".gofastr-plugins-*.json.tmp")
}
