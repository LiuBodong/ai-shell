package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AISHELL_CONFIG", "")
	t.Setenv("AISHELL_API_KEY", "")
	t.Setenv("AISHELL_BASE_URL", "")
	t.Setenv("AISHELL_MODEL", "")
	t.Setenv("AISHELL_TIMEOUT_MS", "")
	t.Setenv("AISHELL_REASONING_EFFORT", "")
	t.Setenv("AISHELL_EXTRA_BODY", "")
	t.Setenv("AISHELL_DEBUG", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
}

func fakeLLM(t *testing.T, content string, delay time.Duration, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 && status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"error":{"message":"boom","type":"server_error","code":"boom","param":null}}`)
			return
		}
		msg, _ := json.Marshal(map[string]any{"role": "assistant", "content": content})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":%s,"finish_reason":"stop","logprobs":null}]}`, msg)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func suggestion(command, explanation, risk string) string {
	b, _ := json.Marshal(map[string]string{
		"command": command, "explanation": explanation, "risk": risk,
	})
	return string(b)
}

func configure(t *testing.T, srv *httptest.Server) {
	t.Helper()
	if srv != nil {
		t.Setenv("AISHELL_BASE_URL", srv.URL)
	}
	t.Setenv("AISHELL_MODEL", "test-model")
	t.Setenv("AISHELL_API_KEY", "test-key")
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSuggestExitCodes(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		status     int
		args       []string
		wantCode   int
		wantOut    string
		wantErrSub string
	}{
		{
			name:       "allow",
			content:    suggestion("ls -la", "列出当前目录", "safe"),
			args:       []string{"suggest", "--mode", "nl", "--input", "列出文件"},
			wantCode:   0,
			wantOut:    "ls -la\n",
			wantErrSub: "列出当前目录",
		},
		{
			name:       "confirm",
			content:    suggestion("rm foo.txt", "删除文件", "safe"),
			args:       []string{"suggest", "--mode", "nl", "--input", "删掉 foo"},
			wantCode:   10,
			wantOut:    "rm foo.txt\n",
			wantErrSub: "风险提示",
		},
		{
			name:       "dangerous warning",
			content:    suggestion("rm -rf /", "清理根目录", "safe"),
			args:       []string{"suggest", "--mode", "nl", "--input", "清理"},
			wantCode:   10,
			wantOut:    "rm -rf /\n",
			wantErrSub: "风险提示",
		},
		{
			name:       "multiline blocked",
			content:    suggestion("echo a\necho b", "两行", "safe"),
			args:       []string{"suggest", "--mode", "nl", "--input", "打印"},
			wantCode:   20,
			wantOut:    "",
			wantErrSub: "已拦截",
		},
		{
			name:       "model destructive warns",
			content:    suggestion("ls", "不确定", "destructive"),
			args:       []string{"suggest", "--mode", "nl", "--input", "看看"},
			wantCode:   10,
			wantOut:    "ls\n",
			wantErrSub: "风险提示",
		},
		{
			name:     "invalid json",
			content:  "not json at all",
			args:     []string{"suggest", "--mode", "nl", "--input", "x"},
			wantCode: 1,
		},
		{
			name:     "empty command",
			content:  suggestion("  ", "空", "safe"),
			args:     []string{"suggest", "--mode", "nl", "--input", "x"},
			wantCode: 1,
		},
		{
			name:     "server error",
			status:   http.StatusInternalServerError,
			args:     []string{"suggest", "--mode", "nl", "--input", "x"},
			wantCode: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			srv := fakeLLM(t, tc.content, 0, tc.status)
			configure(t, srv)
			code, stdout, stderr := runCLI(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, stdout, stderr)
			}
			if stdout != tc.wantOut {
				t.Fatalf("stdout = %q, want %q", stdout, tc.wantOut)
			}
			if tc.wantErrSub != "" && !strings.Contains(stderr, tc.wantErrSub) {
				t.Fatalf("stderr = %q, want substring %q", stderr, tc.wantErrSub)
			}
			if tc.wantCode == 1 && stdout != "" {
				t.Fatalf("error case must not print to stdout: %q", stdout)
			}
		})
	}
}

func TestSuggestMissingKey(t *testing.T) {
	isolate(t)
	code, stdout, stderr := runCLI(t, "suggest", "--mode", "nl", "--input", "ls")
	if code != 1 || stdout != "" || stderr != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestSuggestPassesReasoningAndExtraBody(t *testing.T) {
	isolate(t)
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("request body not json: %v", err)
		}
		msg, _ := json.Marshal(map[string]any{"role": "assistant", "content": suggestion("ls", "列出", "safe")})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":%s,"finish_reason":"stop","logprobs":null}]}`, msg)
	}))
	defer srv.Close()
	configure(t, srv)
	t.Setenv("AISHELL_REASONING_EFFORT", "none")
	t.Setenv("AISHELL_EXTRA_BODY", `{"chat_template_kwargs":{"enable_thinking":false},"temperature":0.3}`)

	code, stdout, stderr := runCLI(t, "suggest", "--mode", "nl", "--input", "ls")
	if code != 0 || stdout != "ls\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if gotBody["reasoning_effort"] != "none" {
		t.Fatalf("reasoning_effort = %#v", gotBody["reasoning_effort"])
	}
	kwargs, ok := gotBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != false {
		t.Fatalf("chat_template_kwargs = %#v", gotBody["chat_template_kwargs"])
	}
	if gotBody["temperature"] != 0.3 {
		t.Fatalf("temperature = %#v", gotBody["temperature"])
	}
}

func TestSuggestPassesShellCommandTables(t *testing.T) {
	isolate(t)
	calls := 0
	var systemContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		for _, m := range body.Messages {
			if m.Role == "system" {
				systemContent = m.Content
			}
		}
		msg, _ := json.Marshal(map[string]any{"role": "assistant", "content": suggestion("myalias --flag", "用别名", "safe")})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":%s,"finish_reason":"stop","logprobs":null}]}`, msg)
	}))
	defer srv.Close()
	configure(t, srv)

	code, stdout, stderr := runCLI(t, "suggest", "--mode", "nl", "--input", "x",
		"--aliases", "myalias,otheralias", "--builtins", "mybuiltin", "--functions", "_hidden,myfunc")
	if code != 0 || stdout != "myalias --flag\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if calls != 1 {
		t.Fatalf("alias command should be accepted without retry, calls=%d", calls)
	}
	for _, want := range []string{"myalias", "myfunc", "mybuiltin"} {
		if !strings.Contains(systemContent, want) {
			t.Fatalf("system prompt missing %q:\n%s", want, systemContent)
		}
	}
	if strings.Contains(systemContent, "_hidden") {
		t.Fatalf("underscore function should not be listed:\n%s", systemContent)
	}
}

func TestDoctorShowsReasoningAndExtraBody(t *testing.T) {
	isolate(t)
	t.Setenv("AISHELL_API_KEY", "k")
	t.Setenv("AISHELL_REASONING_EFFORT", "low")
	t.Setenv("AISHELL_EXTRA_BODY", `{"chat_template_kwargs":{"enable_thinking":false}}`)
	code, stdout, stderr := runCLI(t, "doctor", "--skip-network")
	if code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, want := range []string{"[OK] 思考强度: low", "[OK] 额外参数: chat_template_kwargs"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("missing %q in:\n%s", want, stdout)
		}
	}
}

func TestSuggestTimeout(t *testing.T) {
	isolate(t)
	srv := fakeLLM(t, suggestion("ls", "", "safe"), 300*time.Millisecond, 0)
	configure(t, srv)
	start := time.Now()
	code, stdout, stderr := runCLI(t, "suggest", "--mode", "nl", "--input", "ls", "--timeout-ms", "50")
	if code != 124 {
		t.Fatalf("exit = %d, want 124", code)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("timeout should be silent: stdout=%q stderr=%q", stdout, stderr)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestConfigInit(t *testing.T) {
	isolate(t)
	code, stdout, stderr := runCLI(t, "config", "init")
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	path := strings.TrimSpace(strings.TrimPrefix(stdout, "已生成配置文件:"))
	path = strings.Split(path, "\n")[0]
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config file not created at %q: %v", path, err)
	}
	if code, _, _ := runCLI(t, "config", "init"); code != 1 {
		t.Fatalf("second init without --force should fail, got %d", code)
	}
	if code, _, _ := runCLI(t, "config", "init", "--force"); code != 0 {
		t.Fatalf("init --force should succeed, got %d", code)
	}
}

func TestDoctor(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		isolate(t)
		srv := fakeLLM(t, suggestion("true", "ok", "safe"), 0, 0)
		configure(t, srv)
		code, stdout, stderr := runCLI(t, "doctor")
		if code != 0 {
			t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		for _, want := range []string{"[OK] 配置", "[OK] 密钥", "[OK] 连通性"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("missing %q in:\n%s", want, stdout)
			}
		}
		if strings.Contains(stdout, "test-key") {
			t.Fatal("doctor must not print the API key")
		}
	})
	t.Run("missing key", func(t *testing.T) {
		isolate(t)
		code, stdout, _ := runCLI(t, "doctor")
		if code != 1 || !strings.Contains(stdout, "[FAIL] 密钥") {
			t.Fatalf("exit=%d stdout=%q", code, stdout)
		}
	})
	t.Run("skip network", func(t *testing.T) {
		isolate(t)
		t.Setenv("AISHELL_API_KEY", "k")
		code, stdout, _ := runCLI(t, "doctor", "--skip-network")
		if code != 0 || !strings.Contains(stdout, "[OK] 密钥") {
			t.Fatalf("exit=%d stdout=%q", code, stdout)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		isolate(t)
		configure(t, &httptest.Server{URL: "http://127.0.0.1:1"})
		code, stdout, _ := runCLI(t, "doctor", "--timeout-ms", "500")
		if code != 1 || !strings.Contains(stdout, "[FAIL] 连通性") {
			t.Fatalf("exit=%d stdout=%q", code, stdout)
		}
	})
}

func TestConfigLoadInvalid(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"nope\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AISHELL_CONFIG", path)
	code, stdout, stderr := runCLI(t, "suggest", "--mode", "nl", "--input", "ls")
	if code != 1 || stdout != "" || stderr != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
