package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-shell/internal/config"
	"ai-shell/internal/llm"
	"ai-shell/internal/policy"
	"ai-shell/internal/suggest"
)

const usageText = `aishell - 用 AI 生成和修复 zsh 命令

用法：
  aishell suggest --mode nl|fix-notfound|fix-fail --input <文本> [选项]
  aishell config init [--force]
  aishell doctor [--skip-network] [--timeout-ms <毫秒>]

退出码（suggest）：
  0   正常
  10  命令有风险，已输出但需要确认
  20  被安全策略拦截，未输出命令
  1   调用出错
  124 超时
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 1
	}
	switch args[0] {
	case "suggest":
		return runSuggest(args[1:], stdout, stderr)
	case "config":
		return runConfig(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	default:
		fmt.Fprintf(stderr, "aishell: 未知命令 %q\n\n%s", args[0], usageText)
		return 1
	}
}

func runSuggest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("suggest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts suggest.Options
	var aliasesArg, functionsArg, builtinsArg string
	fs.StringVar(&opts.Mode, "mode", "", "模式：nl、fix-notfound、fix-fail")
	fs.StringVar(&opts.Input, "input", "", "用户输入或待修复的命令")
	fs.StringVar(&opts.Cwd, "cwd", "", "当前目录")
	fs.StringVar(&opts.LastCmd, "last-cmd", "", "上一条命令")
	fs.IntVar(&opts.LastExit, "last-exit", 0, "上一条命令退出码")
	fs.IntVar(&opts.TimeoutMS, "timeout-ms", 0, "超时毫秒数（默认取配置）")
	fs.StringVar(&opts.ZshVersion, "zsh-version", "", "zsh 版本")
	fs.StringVar(&aliasesArg, "aliases", "", "当前 shell 别名，逗号或换行分隔")
	fs.StringVar(&functionsArg, "functions", "", "当前 shell 函数名，逗号或换行分隔")
	fs.StringVar(&builtinsArg, "builtins", "", "当前 shell 内建命令名，逗号或换行分隔")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "用法：aishell suggest --mode nl|fix-notfound|fix-fail --input <文本> [选项]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if strings.TrimSpace(opts.Input) == "" && fs.NArg() > 0 {
		opts.Input = strings.Join(fs.Args(), " ")
	}
	opts.Aliases = splitNames(aliasesArg)
	opts.Functions = splitNames(functionsArg)
	opts.Builtins = splitNames(builtinsArg)

	start := time.Now()
	debug := os.Getenv("AISHELL_DEBUG") == "1"
	fail := func(err error) int {
		code := 1
		if errors.Is(err, suggest.ErrTimeout) {
			code = 124
		}
		if debug {
			debugLog(stderr, fmt.Sprintf("mode=%s elapsed=%s exit=%d err=%v", opts.Mode, time.Since(start), code, err))
		}
		return code
	}

	loaded, err := config.Load()
	if err != nil {
		return fail(err)
	}
	apiKey, _ := loaded.Config.ResolveAPIKey()
	if apiKey == "" {
		return fail(errors.New("未配置 API key"))
	}

	runner := &suggest.Runner{
		Config: loaded.Config,
		Client: newLLMClient(loaded.Config, apiKey),
	}
	result, err := runner.Suggest(context.Background(), opts)
	if err != nil {
		return fail(err)
	}

	writeResult(stdout, stderr, result)
	code := int(result.Verdict)
	if debug {
		debugLog(stderr, fmt.Sprintf("mode=%s elapsed=%s exit=%d", opts.Mode, time.Since(start), code))
	}
	return code
}

func writeResult(stdout, stderr io.Writer, result suggest.Result) {
	switch result.Verdict {
	case policy.Allow:
		fmt.Fprintln(stdout, result.Command)
		writeExplanation(stderr, result.Explanation)
	case policy.Confirm:
		fmt.Fprintln(stdout, result.Command)
		writeExplanation(stderr, result.Explanation)
		fmt.Fprintf(stderr, "aishell: 风险提示：%s（请确认后再执行）\n", result.Reason)
	case policy.Block:
		fmt.Fprintf(stderr, "aishell: 已拦截：%s\n", result.Reason)
	}
}

func writeExplanation(stderr io.Writer, explanation string) {
	if strings.TrimSpace(explanation) != "" {
		fmt.Fprintf(stderr, "aishell: %s\n", explanation)
	}
}

func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "init" {
		fmt.Fprintf(stderr, "用法：aishell config init [--force]\n")
		return 1
	}
	fs := flag.NewFlagSet("config init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "覆盖已存在的配置文件")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	path, err := config.Init(*force)
	if err != nil {
		fmt.Fprintf(stderr, "aishell: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "已生成配置文件: %s\n", path)
	fmt.Fprintf(stdout, "把密钥放进环境变量，例如：export %s=sk-...\n", config.DefaultAPIKeyEnv)
	return 0
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	skipNetwork := fs.Bool("skip-network", false, "跳过网络连通性检查")
	timeoutMS := fs.Int("timeout-ms", 10000, "连通性检查超时毫秒数")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	ok := true
	report := func(pass bool, label, detail string) {
		status := "OK"
		if !pass {
			status = "FAIL"
			ok = false
		}
		fmt.Fprintf(stdout, "[%s] %s: %s\n", status, label, detail)
	}

	loaded, err := config.Load()
	if err != nil {
		report(false, "配置", err.Error())
		return 1
	}
	if loaded.Exists {
		report(true, "配置", loaded.Path)
	} else {
		report(true, "配置", loaded.Path+"（不存在，使用默认值）")
	}

	cfg := loaded.Config
	report(true, "接口", cfg.LLM.BaseURL)
	report(true, "模型", cfg.LLM.Model)
	report(true, "超时", fmt.Sprintf("%dms", cfg.LLM.TimeoutMS))
	if cfg.LLM.ReasoningEffort != "" {
		report(true, "思考强度", cfg.LLM.ReasoningEffort)
	} else {
		report(true, "思考强度", "未指定（由模型或代理决定）")
	}
	if len(cfg.LLM.ExtraBody) > 0 {
		keys := make([]string, 0, len(cfg.LLM.ExtraBody))
		for k := range cfg.LLM.ExtraBody {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		report(true, "额外参数", strings.Join(keys, ", "))
	}

	apiKey, source := cfg.ResolveAPIKey()
	if apiKey == "" {
		report(false, "密钥", fmt.Sprintf("未设置环境变量 %s", source))
		return 1
	}
	report(true, "密钥", fmt.Sprintf("已设置（来自环境变量 %s）", source))

	if *skipNetwork {
		return 0
	}
	if *timeoutMS <= 0 {
		*timeoutMS = 10000
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutMS)*time.Millisecond)
	defer cancel()
	client := newLLMClient(cfg, apiKey)
	_, err = client.Suggest(ctx,
		`你是连通性检查助手。只返回 JSON 对象，command 填 "true"，explanation 填 "ok"，risk 填 "safe"。`,
		`请按上述要求返回 JSON。`,
	)
	if err != nil {
		report(false, "连通性", err.Error())
		return 1
	}
	report(true, "连通性", fmt.Sprintf("正常（耗时 %s）", time.Since(start).Round(time.Millisecond)))
	if !ok {
		return 1
	}
	return 0
}

func splitNames(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func newLLMClient(cfg config.Config, apiKey string) *llm.OpenAIClient {
	return llm.NewOpenAI(llm.Options{
		APIKey:          apiKey,
		BaseURL:         cfg.LLM.BaseURL,
		Model:           cfg.LLM.Model,
		ReasoningEffort: cfg.LLM.ReasoningEffort,
		ExtraBody:       cfg.LLM.ExtraBody,
	})
}

func debugLog(stderr io.Writer, line string) {
	line = time.Now().Format(time.RFC3339) + " " + line
	fmt.Fprintf(stderr, "aishell[debug]: %s\n", line)
	dir, err := os.UserCacheDir()
	if err != nil {
		return
	}
	logDir := filepath.Join(dir, "aishell")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(logDir, "last.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}
