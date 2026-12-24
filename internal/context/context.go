package shellctx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// commonTools 用于在提示词里优先展示常用工具，不再作为可用命令的全集。
var commonTools = []string{
	"ls", "cd", "pwd", "echo", "printf", "cat", "head", "tail", "less", "more",
	"find", "grep", "egrep", "fgrep", "rg", "sed", "awk", "sort", "uniq", "wc",
	"cut", "tr", "xargs", "tee", "diff", "cp", "mv", "rm", "mkdir", "rmdir",
	"touch", "ln", "chmod", "chown", "chgrp", "stat", "file", "du", "df", "tree",
	"tar", "gzip", "gunzip", "bzip2", "xz", "zip", "unzip", "7z",
	"ps", "top", "htop", "kill", "pkill", "killall", "jobs", "nohup", "timeout",
	"env", "printenv", "which", "whereis", "man", "date", "sleep", "watch",
	"uname", "hostname", "id", "whoami", "who", "w", "uptime", "free", "lsof",
	"ss", "netstat", "ping", "dig", "nslookup", "nc", "ssh", "scp", "rsync",
	"curl", "wget", "jq", "yq", "git", "docker", "docker-compose", "kubectl",
	"python", "python3", "pip", "pip3", "uv", "node", "npm", "pnpm", "yarn",
	"go", "cargo", "rustc", "java", "javac", "mvn", "gradle", "gcc", "g++", "make",
	"cmake", "ninja", "vim", "nvim", "nano", "code", "tmux", "screen",
	"ffmpeg", "convert", "magick", "systemctl", "service", "journalctl", "crontab",
	"apt", "apt-get", "dpkg", "dnf", "yum", "rpm", "pacman", "brew", "snap",
	"fd", "fdfind", "bat", "eza", "exa", "zoxide", "fzf", "gh",
}

// defaultBuiltins 是常用 zsh 内建命令的兜底清单；插件调用时会传入当前 shell 的真实内建列表。
var defaultBuiltins = []string{
	".", ":", "[", "alias", "bg", "bindkey", "break", "builtin", "bye",
	"cd", "chdir", "command", "continue", "declare", "dirs", "disable",
	"disown", "echo", "emulate", "enable", "eval", "exec", "exit",
	"export", "false", "fc", "fg", "float", "functions", "getopts", "hash",
	"history", "integer", "jobs", "kill", "let", "limit", "local", "log",
	"logout", "noglob", "popd", "print", "printf", "pushd", "pushln",
	"pwd", "read", "readonly", "rehash", "return", "sched", "set",
	"setopt", "shift", "source", "suspend", "test", "times", "trap",
	"true", "ttyctl", "type", "typeset", "ulimit", "umask", "unalias",
	"unfunction", "unhash", "unlimit", "unset", "unsetopt", "vared",
	"wait", "whence", "where", "which", "zle", "zmodload", "zparseopts",
	"zstyle", "[[",
}

type Options struct {
	Cwd        string
	LastCmd    string
	ZshVersion string
	LastExit   int
	Aliases    []string
	Functions  []string
	Builtins   []string
}

type Info struct {
	OS         string
	ZshVersion string
	Cwd        string
	LastCmd    string
	LastExit   int
	Commands   []string
}

func Collect(ctx context.Context, opts Options) Info {
	cwd := opts.Cwd
	if strings.TrimSpace(cwd) == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}
	zshVersion := opts.ZshVersion
	if strings.TrimSpace(zshVersion) == "" {
		zshVersion = detectZshVersion(ctx)
	}
	return Info{
		OS:         runtime.GOOS + "/" + runtime.GOARCH,
		ZshVersion: zshVersion,
		Cwd:        cwd,
		LastCmd:    opts.LastCmd,
		LastExit:   opts.LastExit,
		Commands:   collectCommands(opts),
	}
}

func collectCommands(opts Options) []string {
	pathNames := scanPathCommands()
	present := make(map[string]struct{}, len(pathNames))
	for _, name := range pathNames {
		present[name] = struct{}{}
	}
	for _, name := range defaultBuiltins {
		present[name] = struct{}{}
	}
	for _, list := range [][]string{opts.Builtins, opts.Aliases} {
		for _, name := range list {
			name = strings.TrimSpace(name)
			if name != "" {
				present[name] = struct{}{}
			}
		}
	}
	for _, name := range opts.Functions {
		name = strings.TrimSpace(name)
		// 以下划线开头的基本是补全函数，不放进提示词也不当作可建议命令
		if name == "" || strings.HasPrefix(name, "_") {
			continue
		}
		present[name] = struct{}{}
	}

	out := make([]string, 0, len(present))
	used := make(map[string]struct{}, len(present))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := used[name]; ok {
			return
		}
		used[name] = struct{}{}
		out = append(out, name)
	}

	// 优先级：常用工具 > 用户别名 > 函数 > 内建命令 > PATH 其余命令
	for _, name := range commonTools {
		if _, ok := present[name]; ok {
			add(name)
		}
	}
	for _, name := range opts.Aliases {
		add(name)
	}
	for _, name := range opts.Functions {
		if !strings.HasPrefix(strings.TrimSpace(name), "_") {
			add(name)
		}
	}
	for _, name := range opts.Builtins {
		add(name)
	}
	for _, name := range defaultBuiltins {
		add(name)
	}

	rest := make([]string, 0, len(pathNames))
	for _, name := range pathNames {
		if _, ok := used[name]; !ok {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func scanPathCommands() []string {
	seen := make(map[string]struct{})
	var names []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	return names
}

func detectZshVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "zsh", "--version").Output()
	if err != nil {
		return "unknown"
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) >= 2 {
		return fields[1]
	}
	return "unknown"
}
