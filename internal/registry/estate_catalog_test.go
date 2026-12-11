package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestEstateCatalogCarriesGPT63Astra checks estate/models.json, the general catalog every estate hub
// loads through models.catalog. GPT-6.3 Astra launched on 11 Dec 2026 and upstream's live catalog has
// not listed it yet, so the estate catalog carries it. Every section where the embedded catalog serves
// GPT-6.2 Astra must serve GPT-6.3 Astra too, with the same Codex subscription limits, and the embedded
// copy must carry it as well so a hub that cannot reach GitHub at start still serves it
// (estate/README.md, t35178).
func TestEstateCatalogCarriesGPT63Astra(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "estate", "models.json"))
	if err != nil {
		t.Fatalf("read estate catalog: %v", err)
	}
	var estate staticModelsJSON
	if err := json.Unmarshal(data, &estate); err != nil {
		t.Fatalf("estate catalog invalid: %v", err)
	}
	if err := validateModelsCatalog(&estate); err != nil {
		t.Fatalf("estate catalog fails validation: %v", err)
	}
	var embedded staticModelsJSON
	if err := json.Unmarshal(embeddedModelsJSON, &embedded); err != nil {
		t.Fatalf("embedded catalog invalid: %v", err)
	}

	sections := []struct {
		name   string
		models []*ModelInfo
	}{
		{name: "codex-team", models: estate.CodexTeam},
		{name: "codex-plus", models: estate.CodexPlus},
		{name: "codex-pro", models: estate.CodexPro},
	}
	embeddedSections := []struct {
		name   string
		models []*ModelInfo
	}{
		{name: "codex-team", models: embedded.CodexTeam},
		{name: "codex-plus", models: embedded.CodexPlus},
		{name: "codex-pro", models: embedded.CodexPro},
	}
	for i, section := range sections {
		model := modelByID(section.models, "gpt-6.3-astra")
		if model == nil {
			t.Fatalf("estate catalog %s lacks gpt-6.3-astra", section.name)
		}
		if modelByID(section.models, "gpt-6.2-astra") == nil {
			t.Fatalf("estate catalog %s dropped gpt-6.2-astra", section.name)
		}
		if model.Version != "gpt-6.3" || model.DisplayName != "GPT 6.3 Astra" {
			t.Errorf("estate catalog %s gpt-6.3-astra = version %q, display %q", section.name, model.Version, model.DisplayName)
		}
		if model.ContextLength != 272000 || model.MaxCompletionTokens != 128000 {
			t.Errorf("estate catalog %s gpt-6.3-astra limits = %d/%d, want 272000/128000", section.name, model.ContextLength, model.MaxCompletionTokens)
		}
		if model.Thinking == nil || len(model.Thinking.Levels) != 5 {
			t.Errorf("estate catalog %s gpt-6.3-astra thinking = %+v, want low..max", section.name, model.Thinking)
		}
		if modelByID(embeddedSections[i].models, "gpt-6.3-astra") == nil {
			t.Errorf("embedded catalog %s lacks gpt-6.3-astra", embeddedSections[i].name)
		}
	}
}

func modelByID(models []*ModelInfo, id string) *ModelInfo {
	for _, model := range models {
		if model != nil && model.ID == id {
			return model
		}
	}
	return nil
}
