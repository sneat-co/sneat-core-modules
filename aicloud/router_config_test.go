// Copyright 2026 Sneat.app

package aicloud

import (
	"reflect"
	"testing"

	"github.com/strongo/aichat/ai"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestProductEnvName(t *testing.T) {
	for product, want := range map[string]string{
		"datatug":      "AI_CLOUD_DATATUG_MODELS",
		"datatug-demo": "AI_CLOUD_DATATUG_DEMO_MODELS",
		"Sneat2":       "AI_CLOUD_SNEAT2_MODELS",
	} {
		if got := ProductEnvName(product, EnvSuffixModels); got != want {
			t.Errorf("ProductEnvName(%q) = %q, want %q", product, got, want)
		}
	}
}

func TestParseModelTable(t *testing.T) {
	got, err := ParseModelTable(" ds-fast:DeepSeek:fast , ,llama3:8b:ollama:Standard,")
	if err != nil {
		t.Fatal(err)
	}
	want := []ModelSpec{
		{ID: "ds-fast", Provider: "deepseek", Class: "fast"},
		{ID: "llama3:8b", Provider: "ollama", Class: "standard"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for _, bad := range []string{"just-an-id", "id:provider"} {
		if _, err := ParseModelTable(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestTableConfigFromEnv(t *testing.T) {
	providers := map[string]ai.LLMProvider{"deepseek": &namedUpstream{name: "deepseek"}}

	t.Run("unset keeps the router with one upstream", func(t *testing.T) {
		_, ok, err := TableConfigFromEnv(envOf(nil), providers, []string{"sneat"})
		if ok || err != nil {
			t.Errorf("ok=%v err=%v, want false, nil", ok, err)
		}
	})

	t.Run("read", func(t *testing.T) {
		cfg, ok, err := TableConfigFromEnv(envOf(map[string]string{
			EnvModels:                            "ds-fast:deepseek:fast,oa-fast:openai:fast",
			EnvChatModel:                         " ds-fast ",
			"AI_CLOUD_DATATUG_CHAT_MODEL":        "oa-fast",
			"AI_CLOUD_DATATUG_MODELS":            "ds-fast, oa-fast",
			"AI_CLOUD_DATATUG_MAX_INPUT_TOKENS":  "24000",
			"AI_CLOUD_DATATUG_MAX_OUTPUT_TOKENS": " 2000 ",
		}), providers, []string{"sneat", "datatug"})
		if !ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if cfg.DefaultModel != "ds-fast" || len(cfg.Models) != 2 || len(cfg.Providers) != 1 {
			t.Errorf("cfg = %+v", cfg)
		}
		if got := cfg.Products["sneat"]; !reflect.DeepEqual(got, ProductPolicy{}) {
			t.Errorf("sneat names nothing: %+v", got)
		}
		want := ProductPolicy{DefaultModel: "oa-fast", AllowedModels: []string{"ds-fast", "oa-fast"}, MaxInputTokens: 24000, MaxOutputTokens: 2000}
		if got := cfg.Products["datatug"]; !reflect.DeepEqual(got, want) {
			t.Errorf("datatug = %+v, want %+v", got, want)
		}
		if _, err := NewTableRouter(cfg); err != nil {
			t.Errorf("the table read from the environment must build: %v", err)
		}
	})

	for name, env := range map[string]map[string]string{
		"bad table":         {EnvModels: "nope"},
		"bad input number":  {EnvModels: "a:p:fast", "AI_CLOUD_SNEAT_MAX_INPUT_TOKENS": "many"},
		"negative output":   {EnvModels: "a:p:fast", "AI_CLOUD_SNEAT_MAX_OUTPUT_TOKENS": "-5"},
		"bad output number": {EnvModels: "a:p:fast", "AI_CLOUD_SNEAT_MAX_OUTPUT_TOKENS": "1.5"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok, err := TableConfigFromEnv(envOf(env), providers, []string{"sneat"}); !ok || err == nil {
				t.Errorf("ok=%v err=%v, want true and an error (a bad value is never ignored)", ok, err)
			}
		})
	}
}
