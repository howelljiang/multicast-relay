package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type ScriptFile struct {
	Metadata Metadata       `json:"metadata"`
	BaseURL  string         `json:"baseUrl"`
	Models   map[string]any `json:"models"`
	Script   string         `json:"script"`
}

func LoadScripts(dir string) ([]Script, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var scripts []Script
	for _, entry := range entries {
		if entry.IsDir() {
			if _, err := os.Stat(filepath.Join(dir, entry.Name()+".json")); err == nil {
				continue
			}
			script, err := loadProviderDir(filepath.Join(dir, entry.Name()), entry.Name())
			if err != nil {
				return nil, err
			}
			if script.Name != "" {
				scripts = append(scripts, script)
			}
			continue
		}
		if strings.HasSuffix(entry.Name(), ".json") && entry.Name() != "snippets.json" && entry.Name() != "metadata.json" && entry.Name() != "models.json" {
			script, err := loadProviderJSON(filepath.Join(dir, entry.Name()))
			if err != nil {
				return nil, err
			}
			if script.Name != "" {
				scripts = append(scripts, script)
			}
		}
	}
	return scripts, nil
}

func loadProviderDir(dir, fallback string) (Script, error) {
	source, err := os.ReadFile(filepath.Join(dir, "provider.js"))
	if err != nil {
		if os.IsNotExist(err) {
			return Script{}, nil
		}
		return Script{}, err
	}
	models := map[string]any{}
	if data, err := os.ReadFile(filepath.Join(dir, "models.json")); err == nil {
		if err := json.Unmarshal(data, &models); err != nil {
			return Script{}, fmt.Errorf("parse %s models.json: %w", fallback, err)
		}
	}
	baseURL := ""
	if data, err := os.ReadFile(filepath.Join(dir, "metadata.json")); err == nil {
		var meta struct {
			BaseURL string `json:"baseUrl"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return Script{}, fmt.Errorf("parse %s metadata.json: %w", fallback, err)
		}
		baseURL = meta.BaseURL
	}
	return Script{Name: fallback, Source: string(source), BaseURL: baseURL, Models: models}, nil
}

func loadProviderJSON(path string) (Script, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Script{}, err
	}
	var file ScriptFile
	if err := json.Unmarshal(data, &file); err != nil {
		return Script{}, fmt.Errorf("parse %s: %w", path, err)
	}
	name := file.Metadata.Provider
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".json")
	}
	return Script{Name: name, Source: file.Script, BaseURL: file.BaseURL, Models: file.Models}, nil
}
