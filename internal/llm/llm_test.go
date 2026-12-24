package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func completionJSON(content string) string {
	msg, _ := json.Marshal(map[string]any{"role": "assistant", "content": content})
	return fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":%s,"finish_reason":"stop","logprobs":null}]}`, msg)
}

func TestSuggestNormalJSON(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("request body not json: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, completionJSON(`{"command":"git status --short","explanation":"查看改动","risk":"safe"}`))
	}))
	defer srv.Close()

	client := NewOpenAI(Options{APIKey: "test-key", BaseURL: srv.URL + "/", Model: "test-model"})
	result, err := client.Suggest(context.Background(), "sys", "usr")
	if err != nil {
		t.Fatal(err)
	}
	if result.Command != "git status --short" || result.Explanation != "查看改动" || result.Risk != "safe" {
		t.Fatalf("unexpected result: %+v", result)
	}
	rf, ok := gotBody["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("expected json_schema response_format, got %#v", gotBody["response_format"])
	}
	if gotBody["model"] != "test-model" {
		t.Fatalf("unexpected model: %v", gotBody["model"])
	}
	if _, ok := gotBody["reasoning_effort"]; ok {
		t.Fatalf("reasoning_effort should be omitted when not configured: %v", gotBody["reasoning_effort"])
	}
}

func TestSuggestReasoningAndExtraBody(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("request body not json: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, completionJSON(`{"command":"ls","explanation":"e","risk":"safe"}`))
	}))
	defer srv.Close()

	client := NewOpenAI(Options{
		APIKey:          "k",
		BaseURL:         srv.URL,
		Model:           "m",
		ReasoningEffort: " HIGH ",
		ExtraBody: map[string]any{
			"chat_template_kwargs": map[string]any{"enable_thinking": false},
			"temperature":          0.2,
			"x.y":                  "literal-dot-key",
			"nested":               map[string]any{"a": []any{1, 2}},
		},
	})
	if _, err := client.Suggest(context.Background(), "sys", "usr"); err != nil {
		t.Fatal(err)
	}
	if gotBody["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort = %#v, want high", gotBody["reasoning_effort"])
	}
	kwargs, ok := gotBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != false {
		t.Fatalf("extra_body chat_template_kwargs not merged: %#v", gotBody["chat_template_kwargs"])
	}
	if gotBody["temperature"] != 0.2 {
		t.Fatalf("extra_body temperature = %#v", gotBody["temperature"])
	}
	if gotBody["x.y"] != "literal-dot-key" {
		t.Fatalf("dotted key should stay top-level: %#v (body keys: %#v)", gotBody["x.y"], gotBody)
	}
	if _, wrong := gotBody["x"]; wrong {
		t.Fatalf("dotted key should not create nested object: %#v", gotBody["x"])
	}
	nested, ok := gotBody["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested extra_body not merged: %#v", gotBody["nested"])
	}
	arr, ok := nested["a"].([]any)
	if !ok || len(arr) != 2 || arr[0].(float64) != 1 || arr[1].(float64) != 2 {
		t.Fatalf("nested array mismatch: %#v", nested["a"])
	}
}

func TestSuggestFallbackWithoutResponseFormat(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"response_format json_schema is not supported","type":"invalid_request_error","code":"invalid_request_error","param":null}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "response_format") {
			t.Errorf("fallback request should not contain response_format")
		}
		if !strings.Contains(string(raw), `"chat_template_kwargs"`) {
			t.Errorf("fallback request should keep extra_body, got: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, completionJSON("```json\n{\"command\":\"ls -la\",\"explanation\":\"列出文件\",\"risk\":\"safe\"}\n```"))
	}))
	defer srv.Close()

	client := NewOpenAI(Options{
		APIKey:    "k",
		BaseURL:   srv.URL,
		Model:     "m",
		ExtraBody: map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": false}},
	})
	result, err := client.Suggest(context.Background(), "sys", "usr")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 calls, got %d", calls.Load())
	}
	if result.Command != "ls -la" {
		t.Fatalf("unexpected command: %q", result.Command)
	}
}

func TestSuggestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	client := NewOpenAI(Options{APIKey: "k", BaseURL: srv.URL, Model: "m"})
	_, err := client.Suggest(ctx, "sys", "usr")
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestSuggestNoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[]}`)
	}))
	defer srv.Close()
	client := NewOpenAI(Options{APIKey: "k", BaseURL: srv.URL, Model: "m"})
	if _, err := client.Suggest(context.Background(), "sys", "usr"); err == nil {
		t.Fatal("expected error for empty choices")
	}
}

func TestParseResult(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantCmd string
		wantErr bool
	}{
		{"plain", `{"command":"ls","explanation":"e","risk":"safe"}`, "ls", false},
		{"fenced", "```json\n{\"command\":\"ls\",\"explanation\":\"e\",\"risk\":\"safe\"}\n```", "ls", false},
		{"prose with fence", "好的：\n```json\n{\"command\":\"ls\",\"explanation\":\"e\",\"risk\":\"safe\"}\n```", "ls", false},
		{"backtick command", `{"command":"` + "`ls -la`" + `","explanation":"e","risk":"safe"}`, "ls -la", false},
		{"empty", "", "", true},
		{"not json", "ls -la", "", true},
		{"broken json", `{"command":`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParseResult(tc.content)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Command != tc.wantCmd {
				t.Fatalf("command = %q, want %q", res.Command, tc.wantCmd)
			}
		})
	}
}
