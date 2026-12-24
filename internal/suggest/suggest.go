package suggest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"ai-shell/internal/config"
	shellctx "ai-shell/internal/context"
	"ai-shell/internal/llm"
	"ai-shell/internal/policy"
	"ai-shell/internal/prompt"
)

var (
	ErrTimeout      = errors.New("请求超时")
	ErrEmptyInput   = errors.New("输入为空")
	ErrInvalidMode  = errors.New("不支持的模式")
	ErrEmptyCommand = errors.New("模型返回空命令")
)

type Options struct {
	Mode       string
	Input      string
	Cwd        string
	LastCmd    string
	LastExit   int
	TimeoutMS  int
	ZshVersion string
	Aliases    []string
	Functions  []string
	Builtins   []string
}

type Result struct {
	Verdict     policy.Verdict
	Command     string
	Explanation string
	Reason      string
}

type Runner struct {
	Config config.Config
	Client llm.Client
}

func (r *Runner) Suggest(ctx context.Context, opts Options) (Result, error) {
	switch opts.Mode {
	case prompt.ModeNL, prompt.ModeFixNotfound, prompt.ModeFixFail:
	default:
		return Result{}, fmt.Errorf("%w: %q", ErrInvalidMode, opts.Mode)
	}
	if strings.TrimSpace(opts.Input) == "" {
		return Result{}, ErrEmptyInput
	}

	timeoutMS := opts.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = r.Config.LLM.TimeoutMS
	}
	if timeoutMS <= 0 {
		timeoutMS = config.DefaultTimeoutMS
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()

	info := shellctx.Collect(ctx, shellctx.Options{
		Cwd:        opts.Cwd,
		LastCmd:    opts.LastCmd,
		ZshVersion: opts.ZshVersion,
		LastExit:   opts.LastExit,
		Aliases:    opts.Aliases,
		Functions:  opts.Functions,
		Builtins:   opts.Builtins,
	})
	system, user := prompt.Build(prompt.Input{
		Mode:       opts.Mode,
		UserInput:  opts.Input,
		Cwd:        info.Cwd,
		LastCmd:    info.LastCmd,
		LastExit:   info.LastExit,
		OS:         info.OS,
		ZshVersion: info.ZshVersion,
		Commands:   info.Commands,
	})

	modelResult, err := r.Client.Suggest(ctx, system, user)
	if err != nil {
		return Result{}, r.requestError(ctx, err)
	}
	modelResult.Command = llm.CleanCommand(modelResult.Command)
	if modelResult.Command == "" {
		return Result{}, ErrEmptyCommand
	}

	verdict, reason := policy.Check(modelResult.Command, modelResult.Risk, r.Config.Security.ExtraBlocked)
	if verdict == policy.Block {
		return Result{
			Verdict:     verdict,
			Command:     modelResult.Command,
			Explanation: modelResult.Explanation,
			Reason:      reason,
		}, nil
	}

	if missing := unknownCommand(modelResult.Command, info.Commands); missing != "" {
		similar := similarCommands(missing, info.Commands, 10)
		retryResult, retryErr := r.Client.Suggest(ctx, system, retryUserPrompt(user, missing, similar))
		if retryErr != nil {
			if errors.Is(retryErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Result{}, ErrTimeout
			}
			return Result{
				Verdict: policy.Block,
				Reason:  fmt.Sprintf("模型生成的命令使用了不存在的命令：%s", missing),
			}, nil
		}
		retryResult.Command = llm.CleanCommand(retryResult.Command)
		if retryResult.Command == "" {
			return Result{}, ErrEmptyCommand
		}
		verdict, reason = policy.Check(retryResult.Command, retryResult.Risk, r.Config.Security.ExtraBlocked)
		if verdict == policy.Block {
			return Result{
				Verdict:     verdict,
				Command:     retryResult.Command,
				Explanation: retryResult.Explanation,
				Reason:      reason,
			}, nil
		}
		if missing2 := unknownCommand(retryResult.Command, info.Commands); missing2 != "" {
			return Result{
				Verdict: policy.Block,
				Reason:  fmt.Sprintf("模型生成的命令使用了不存在的命令：%s", missing2),
			}, nil
		}
		modelResult = retryResult
	}

	return Result{
		Verdict:     verdict,
		Command:     modelResult.Command,
		Explanation: modelResult.Explanation,
		Reason:      reason,
	}, nil
}

func (r *Runner) requestError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	return err
}

var reservedCommands = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true,
	"for": true, "while": true, "until": true, "do": true, "done": true,
	"case": true, "esac": true, "in": true, "function": true, "select": true,
	"repeat": true, "time": true, "coproc": true, "{": true, "}": true,
	"!": true, "[[": true, "]]": true,
}

// unknownCommand 检查命令首个可执行词是否在当前可用命令集合中；无法判断时返回空字符串。
func unknownCommand(cmd string, commands []string) string {
	word := firstExecutable(cmd)
	if word == "" {
		return ""
	}
	for _, name := range commands {
		if name == word {
			return ""
		}
	}
	return word
}

func firstExecutable(cmd string) string {
	s := strings.TrimLeft(cmd, " \t")
	for {
		word, rest := takeWord(s)
		if word == "" {
			return ""
		}
		if isEnvAssignment(word) {
			s = strings.TrimLeft(rest, " \t")
			continue
		}
		return cleanExecutableWord(word)
	}
}

func takeWord(s string) (word, rest string) {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' || strings.ContainsRune(";|&()<>", rune(c)) {
			return b.String(), s[i:]
		}
		b.WriteByte(c)
	}
	return b.String(), ""
}

func isEnvAssignment(word string) bool {
	i := strings.IndexByte(word, '=')
	if i <= 0 {
		return false
	}
	for j, r := range word[:i] {
		if j == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
			continue
		}
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func cleanExecutableWord(word string) string {
	if word == "" {
		return ""
	}
	if word[0] == '\'' || word[0] == '"' || word[0] == '`' {
		return ""
	}
	if strings.ContainsAny(word, "$`*?[]{}~()<>=!\\#") {
		return ""
	}
	if strings.ContainsRune(word, '/') || strings.HasPrefix(word, "-") {
		return ""
	}
	if reservedCommands[word] || strings.Trim(word, "0123456789") == "" {
		return ""
	}
	return word
}

func retryUserPrompt(user, missing string, similar []string) string {
	var b strings.Builder
	b.WriteString(user)
	fmt.Fprintf(&b, "\n上一次给出的命令使用了当前环境不存在的命令：%s。\n", missing)
	if len(similar) > 0 {
		fmt.Fprintf(&b, "实际可用且名称相近的命令：%s。\n", strings.Join(similar, "、"))
	} else {
		b.WriteString("没有找到名称相近的实际可用命令，请改用已列出的基础命令。\n")
	}
	b.WriteString("请重新给出一条只使用实际可用命令的 zsh 命令，仍按要求返回 JSON。\n")
	return b.String()
}

func similarCommands(missing string, commands []string, limit int) []string {
	type match struct {
		name string
		dist int
	}
	lowerMissing := strings.ToLower(missing)
	var matches []match
	for _, name := range commands {
		lower := strings.ToLower(name)
		d := levenshtein(lowerMissing, lower)
		closeEnough := d <= 2 ||
			(len(lowerMissing) >= 2 && (strings.Contains(lower, lowerMissing) || strings.Contains(lowerMissing, lower)))
		if closeEnough {
			matches = append(matches, match{name: name, dist: d})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		return matches[i].name < matches[j].name
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.name)
	}
	return out
}

func levenshtein(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			del := cur[j-1] + 1
			ins := prev[j] + 1
			sub := prev[j-1] + cost
			v := del
			if ins < v {
				v = ins
			}
			if sub < v {
				v = sub
			}
			cur[j] = v
		}
		prev = cur
	}
	return prev[len(br)]
}
