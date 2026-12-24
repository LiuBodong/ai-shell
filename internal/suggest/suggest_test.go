package suggest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-shell/internal/config"
	"ai-shell/internal/llm"
	"ai-shell/internal/policy"
)

type fakeClient struct {
	fn func(ctx context.Context, system, user string) (llm.Result, error)
}

func (f fakeClient) Suggest(ctx context.Context, system, user string) (llm.Result, error) {
	return f.fn(ctx, system, user)
}

func newRunner(fn func(ctx context.Context, system, user string) (llm.Result, error)) *Runner {
	return &Runner{
		Config: config.Default(),
		Client: fakeClient{fn: fn},
	}
}

func TestSuggestAllow(t *testing.T) {
	var gotSystem, gotUser string
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		gotSystem, gotUser = system, user
		return llm.Result{Command: "ls -la", Explanation: "列出文件", Risk: "safe"}, nil
	})
	res, err := runner.Suggest(context.Background(), Options{
		Mode: "nl", Input: "列出文件", Cwd: "/tmp", ZshVersion: "5.9",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Allow || res.Command != "ls -la" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(gotSystem, "/tmp") || !strings.Contains(gotUser, "列出文件") {
		t.Fatalf("prompt not built correctly:\nsystem=%s\nuser=%s", gotSystem, gotUser)
	}
}

func TestSuggestConfirmAndBlock(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "rm foo", Risk: "safe"}, nil
	})
	res, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "删掉 foo"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Confirm {
		t.Fatalf("expected confirm, got %+v", res)
	}

	runner = newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "rm -rf /", Risk: "safe"}, nil
	})
	res, err = runner.Suggest(context.Background(), Options{Mode: "nl", Input: "清理"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Confirm {
		t.Fatalf("dangerous command should require confirmation, got %+v", res)
	}
	if !strings.Contains(res.Reason, "高风险操作") {
		t.Fatalf("expected high risk reason, got %+v", res)
	}

	runner = newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "ls -la", Risk: "destructive"}, nil
	})
	res, err = runner.Suggest(context.Background(), Options{Mode: "nl", Input: "看看"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Confirm {
		t.Fatalf("model destructive risk should require confirmation, got %+v", res)
	}
}

func TestSuggestMultilineRejected(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "echo a\necho b", Risk: "safe"}, nil
	})
	res, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "打印"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Block {
		t.Fatalf("expected multiline command to be blocked, got %+v", res)
	}
}

func TestSuggestEmptyCommand(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "   ", Risk: "safe"}, nil
	})
	if _, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "x"}); !errors.Is(err, ErrEmptyCommand) {
		t.Fatalf("expected ErrEmptyCommand, got %v", err)
	}
}

func TestSuggestInvalidInput(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		t.Fatal("client should not be called")
		return llm.Result{}, nil
	})
	if _, err := runner.Suggest(context.Background(), Options{Mode: "bogus", Input: "x"}); !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("expected ErrInvalidMode, got %v", err)
	}
	if _, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "  "}); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("expected ErrEmptyInput, got %v", err)
	}
}

func TestSuggestTimeout(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		<-ctx.Done()
		return llm.Result{}, ctx.Err()
	})
	_, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "x", TimeoutMS: 30})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
}

func TestSuggestTimeoutNotRetried(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
		return llm.Result{}, context.DeadlineExceeded
	})
	start := time.Now()
	_, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "x", TimeoutMS: 40})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestSuggestExtraBlocked(t *testing.T) {
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		return llm.Result{Command: "echo hi", Risk: "safe"}, nil
	})
	runner.Config.Security.ExtraBlocked = []string{`^echo\b`}
	res, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != policy.Confirm {
		t.Fatalf("extra rule should require confirmation, got %+v", res)
	}
}

func TestSuggestAcceptsBuiltinAliasAndPathCommands(t *testing.T) {
	cases := []string{"cd /tmp", "myalias foo", "mybuiltin arg", "ls -la"}
	for _, cmd := range cases {
		t.Run(cmd, func(t *testing.T) {
			runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
				return llm.Result{Command: cmd, Explanation: "ok", Risk: "safe"}, nil
			})
			res, err := runner.Suggest(context.Background(), Options{
				Mode: "nl", Input: "x", Aliases: []string{"myalias"}, Builtins: []string{"mybuiltin"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.Verdict != policy.Allow || res.Command != cmd {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestSuggestRetriesUnknownCommand(t *testing.T) {
	calls := 0
	var secondUser string
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		calls++
		if calls == 1 {
			return llm.Result{Command: "aishell_missing_cmd_xyz --flag", Explanation: "e", Risk: "safe"}, nil
		}
		secondUser = user
		return llm.Result{Command: "ls -la", Explanation: "ok", Risk: "safe"}, nil
	})
	res, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "列出"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 model calls, got %d", calls)
	}
	if !strings.Contains(secondUser, "aishell_missing_cmd_xyz") {
		t.Fatalf("retry prompt should mention missing command:\n%s", secondUser)
	}
	if res.Verdict != policy.Allow || res.Command != "ls -la" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestSuggestBlocksUnknownAfterRetry(t *testing.T) {
	calls := 0
	runner := newRunner(func(ctx context.Context, system, user string) (llm.Result, error) {
		calls++
		if calls == 1 {
			return llm.Result{Command: "aishell_missing_one", Risk: "safe"}, nil
		}
		return llm.Result{Command: "aishell_missing_two", Risk: "safe"}, nil
	})
	res, err := runner.Suggest(context.Background(), Options{Mode: "nl", Input: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 model calls, got %d", calls)
	}
	if res.Verdict != policy.Block || !strings.Contains(res.Reason, "aishell_missing_two") {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestFirstExecutable(t *testing.T) {
	cases := []struct{ cmd, want string }{
		{"ls -la", "ls"},
		{"FOO=1 BAR='a b' git status", "git"},
		{"sudo apt install x", "sudo"},
		{"./script.sh", ""},
		{"/bin/ls", ""},
		{`"git" status`, ""},
		{"echo $HOME", "echo"},
		{"if true; then ls; fi", ""},
		{"2>/dev/null ls", ""},
		{"find . -name '*.go' | head", "find"},
	}
	for _, tc := range cases {
		if got := firstExecutable(tc.cmd); got != tc.want {
			t.Errorf("firstExecutable(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}
