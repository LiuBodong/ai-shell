package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AISHELL_CONFIG", "")
	t.Setenv("AISHELL_API_KEY", "")
	t.Setenv("AISHELL_BASE_URL", "")
	t.Setenv("AISHELL_MODEL", "")
	t.Setenv("AISHELL_API_KEY_ENV", "")
	t.Setenv("AISHELL_TIMEOUT_MS", "")
	t.Setenv("AISHELL_REASONING_EFFORT", "")
	t.Setenv("AISHELL_EXTRA_BODY", "")
}

func TestLoadDefaultsWhenMissing(t *testing.T) {
	isolate(t)
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Exists {
		t.Fatal("expected no config file")
	}
	if loaded.Config.LLM.BaseURL != DefaultBaseURL || loaded.Config.LLM.Model != DefaultModel {
		t.Fatalf("unexpected defaults: %+v", loaded.Config)
	}
	if loaded.Config.Behavior.AutoExecute {
		t.Fatal("auto_execute must default to false")
	}
}

func TestLoadFileAndEnvOverride(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[llm]
base_url = "http://127.0.0.1:8080/v1"
model = "local-model"
api_key_env = "MY_KEY"
timeout_ms = 1500
reasoning_effort = "Low"

[llm.extra_body]
chat_template_kwargs = { enable_thinking = false }
top_level = "from-file"

[security]
extra_blocked = ["^forbidden"]
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AISHELL_CONFIG", path)
	t.Setenv("AISHELL_TIMEOUT_MS", "2500")
	t.Setenv("AISHELL_REASONING_EFFORT", "high")
	t.Setenv("AISHELL_EXTRA_BODY", `{"chat_template_kwargs":{"enable_thinking":true},"temperature":0.3}`)
	t.Setenv("MY_KEY", "secret-value")

	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Exists || loaded.Path != path {
		t.Fatalf("unexpected path: %+v", loaded)
	}
	if loaded.Config.LLM.BaseURL != "http://127.0.0.1:8080/v1" {
		t.Fatalf("unexpected base url: %s", loaded.Config.LLM.BaseURL)
	}
	if loaded.Config.LLM.Model != "local-model" {
		t.Fatalf("unexpected model: %s", loaded.Config.LLM.Model)
	}
	if loaded.Config.LLM.TimeoutMS != 2500 {
		t.Fatalf("env timeout not applied: %d", loaded.Config.LLM.TimeoutMS)
	}
	if loaded.Config.LLM.ReasoningEffort != "high" {
		t.Fatalf("reasoning effort = %q, want high", loaded.Config.LLM.ReasoningEffort)
	}
	kwargs, ok := loaded.Config.LLM.ExtraBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != true {
		t.Fatalf("env extra_body should override nested value: %#v", loaded.Config.LLM.ExtraBody)
	}
	if loaded.Config.LLM.ExtraBody["top_level"] != "from-file" {
		t.Fatalf("file extra_body key lost: %#v", loaded.Config.LLM.ExtraBody)
	}
	if loaded.Config.LLM.ExtraBody["temperature"] != 0.3 {
		t.Fatalf("env extra_body key missing: %#v", loaded.Config.LLM.ExtraBody)
	}
	key, source := loaded.Config.ResolveAPIKey()
	if key != "secret-value" || source != "MY_KEY" {
		t.Fatalf("ResolveAPIKey = %q, %q", key, source)
	}
}

func TestResolveAPIKeyPrefersDirect(t *testing.T) {
	isolate(t)
	cfg := Default()
	cfg.LLM.APIKeyEnv = "MY_KEY"
	t.Setenv("MY_KEY", "from-config-env")
	t.Setenv("AISHELL_API_KEY", "direct")
	key, source := cfg.ResolveAPIKey()
	if key != "direct" || source != "AISHELL_API_KEY" {
		t.Fatalf("ResolveAPIKey = %q, %q", key, source)
	}
}

func TestValidate(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	cfg.LLM.BaseURL = "ftp://example.com"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid url error")
	}
	cfg = Default()
	cfg.Security.ExtraBlocked = []string{"(["}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid regex error")
	}
	cfg = Default()
	cfg.LLM.ReasoningEffort = "extreme"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid reasoning_effort error")
	}
	for _, key := range []string{"model", "messages", "response_format", "reasoning_effort"} {
		cfg = Default()
		cfg.LLM.ExtraBody = map[string]any{key: "x"}
		if err := cfg.Validate(); err == nil {
			t.Fatalf("expected reserved key %q error", key)
		}
	}
	cfg = Default()
	cfg.LLM.ExtraBody = map[string]any{"temperature": 0.2, "chat_template_kwargs": map[string]any{"enable_thinking": false}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid extra_body rejected: %v", err)
	}
}

func TestExtraBodyEnvErrors(t *testing.T) {
	isolate(t)
	t.Setenv("AISHELL_EXTRA_BODY", "not json")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid JSON error")
	}
	t.Setenv("AISHELL_EXTRA_BODY", `[1,2]`)
	if _, err := Load(); err == nil {
		t.Fatal("expected non-object error")
	}
	t.Setenv("AISHELL_EXTRA_BODY", `null`)
	if _, err := Load(); err == nil {
		t.Fatal("expected null error")
	}
}

func TestReasoningAndExtraBodyFromFile(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[llm]
reasoning_effort = "low"
[llm.extra_body]
chat_template_kwargs = { enable_thinking = false }
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AISHELL_CONFIG", path)
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Config.LLM.ReasoningEffort != "low" {
		t.Fatalf("reasoning effort = %q", loaded.Config.LLM.ReasoningEffort)
	}
	kwargs, ok := loaded.Config.LLM.ExtraBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != false {
		t.Fatalf("extra_body = %#v", loaded.Config.LLM.ExtraBody)
	}
}

func TestInit(t *testing.T) {
	isolate(t)
	path, err := Init(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "api_key_env") {
		t.Fatalf("template missing api_key_env:\n%s", data)
	}
	if !strings.Contains(string(data), "reasoning_effort") || !strings.Contains(string(data), "llm.extra_body") {
		t.Fatalf("template missing reasoning_effort/extra_body:\n%s", data)
	}
	if _, err := Init(false); err == nil {
		t.Fatal("expected error when file exists")
	}
	if _, err := Init(true); err != nil {
		t.Fatalf("force init failed: %v", err)
	}
}
