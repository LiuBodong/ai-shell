package policy

import (
	"fmt"
	"regexp"
	"strings"
)

type Verdict int

const (
	Allow   Verdict = 0
	Confirm Verdict = 10
	Block   Verdict = 20
)

// Check 以本地规则为准，并结合模型给出的 risk 取更严格的结果。
// 危险操作只给出风险提示并要求确认（Confirm）；只有无法安全使用的输出才拦截（Block）。
func Check(cmd string, modelRisk string, extraBlocked []string) (Verdict, string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return Block, "命令为空"
	}
	if reason, ok := checkControlChars(cmd); ok {
		return Block, reason
	}
	local, reason := Allow, ""
	if danger, ok := checkDangerous(cmd, extraBlocked); ok {
		local, reason = Confirm, "高风险操作："+danger
	} else {
		local, reason = checkConfirm(cmd)
	}
	modelVerdict, modelReason := riskVerdict(modelRisk)
	if modelVerdict > local {
		return modelVerdict, modelReason
	}
	return local, reason
}

func checkControlChars(cmd string) (string, bool) {
	for _, r := range cmd {
		if r == '\n' || r == '\r' || r == 0 {
			return "命令包含换行或 NUL 字符，已拒绝", true
		}
		if r < 0x20 && r != '\t' {
			return fmt.Sprintf("命令包含控制字符 U+%04X，已拒绝", r), true
		}
	}
	return "", false
}

type dangerousRule struct {
	name   string
	reason string
	match  func(string) bool
}

var dangerousRules = []dangerousRule{
	{
		name:   "fork-bomb",
		reason: "疑似 fork 炸弹",
		match: func(cmd string) bool {
			return forkBombRe.MatchString(cmd)
		},
	},
	{
		name:   "mkfs",
		reason: "会格式化文件系统（mkfs）",
		match: func(cmd string) bool {
			return mkfsRe.MatchString(cmd)
		},
	},
	{
		name:   "dd-device",
		reason: "用 dd 直接写入块设备",
		match: func(cmd string) bool {
			return ddDeviceRe.MatchString(cmd)
		},
	},
	{
		name:   "rm-critical",
		reason: "递归删除根目录、家目录或系统目录",
		match: func(cmd string) bool {
			return matchDangerousRM(cmd)
		},
	},
	{
		name:   "download-exec",
		reason: "下载后直接执行的管道命令",
		match: func(cmd string) bool {
			return downloadExecRe.MatchString(cmd)
		},
	},
	{
		name:   "sensitive-file",
		reason: "写入系统敏感文件",
		match: func(cmd string) bool {
			return matchSensitiveFileWrite(cmd)
		},
	},
	{
		name:   "system-dir-write",
		reason: "覆盖系统目录",
		match: func(cmd string) bool {
			cleaned := stripSafeDevRedirects(cmd)
			return systemDirWriteRe.MatchString(cleaned)
		},
	},
}

var (
	forkBombRe       = regexp.MustCompile(`:\s*\(\s*\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`)
	mkfsRe           = regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?mkfs(\.[a-z0-9]+)?(\s|$)`)
	ddDeviceRe       = regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?dd(\s|$)[^;|&]*\bof=/dev/`)
	downloadExecRe   = regexp.MustCompile(`(?i)\b(curl|wget)\b[^|;&\n]*\|\s*(sudo\s+)?([^\s|;&/]+/)?(env\s+)?(ba|z|da|k)?sh\b|\b(curl|wget)\b[^|;&\n]*\|\s*(sudo\s+)?(python3?|perl|ruby|node)\b|\b(ba|z|da)?sh\s+(?:-\S+\s+)*<\(\s*(curl|wget)\b`)
	systemDirWriteRe = regexp.MustCompile(`(>>?|&>|\btee\s+(-a\s+)?)\s*["']?/(usr|bin|sbin|lib|lib64|etc|boot|proc|sys)(/|["'\s;&|]|$)`)
	rmCmdRe          = regexp.MustCompile(`(?:^|[;&|(\n` + "`" + `])\s*(?:sudo\s+(?:-[^\s]+\s+)*)?rm\s+([^;&|)\n` + "`" + `]+)`)
	sensitivePathRe  = regexp.MustCompile(`/etc/(passwd|shadow|sudoers|fstab|group|gshadow)\b`)
	sensitiveWriteRe = regexp.MustCompile(`(>>?|&>|\btee\b|\bsed\s+-i|\b(cp|mv|install|ln|truncate|chmod|chown|dd)\b)`)
)

var dangerousTargets = map[string]bool{
	"/":        true,
	"/*":       true,
	"~":        true,
	"~/":       true,
	"~/*":      true,
	"$HOME":    true,
	"$HOME/":   true,
	"${HOME}":  true,
	"${HOME}/": true,
}

var dangerousSystemDirs = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/dev", "/proc", "/sys", "/var"}

func matchDangerousRM(cmd string) bool {
	for _, m := range rmCmdRe.FindAllStringSubmatch(cmd, -1) {
		args := splitArgs(m[1])
		recursive := false
		targets := make([]string, 0, len(args))
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				if strings.HasPrefix(arg, "--") {
					if arg == "--recursive" {
						recursive = true
					}
					continue
				}
				if strings.ContainsAny(arg[1:], "rR") {
					recursive = true
				}
				continue
			}
			targets = append(targets, arg)
		}
		// rm -r / 即使没有 -f 也属于危险操作
		if !recursive {
			continue
		}
		for _, target := range targets {
			t := strings.Trim(target, `"'`)
			if dangerousTargets[t] {
				return true
			}
			trimmed := strings.TrimSuffix(t, "/")
			for _, dir := range dangerousSystemDirs {
				if trimmed == dir || trimmed == dir+"/*" {
					return true
				}
			}
		}
	}
	return false
}

// splitArgs 做简单的按空白切分，并通过引号保持带空格的参数完整。
func splitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	inArg := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inArg = true
		case r == ' ' || r == '\t':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

func matchSensitiveFileWrite(cmd string) bool {
	if !sensitivePathRe.MatchString(cmd) {
		return false
	}
	return sensitiveWriteRe.MatchString(stripSafeDevRedirects(cmd))
}

func stripSafeDevRedirects(cmd string) string {
	return safeDevRedirectRe.ReplaceAllString(cmd, " ")
}

var safeDevRedirectRe = regexp.MustCompile(`>>?\s*/dev/(null|stdout|stderr|tty|fd/[0-9]+)\b`)

func checkDangerous(cmd string, extraBlocked []string) (string, bool) {
	for _, rule := range dangerousRules {
		if rule.match(cmd) {
			return rule.reason, true
		}
	}
	for _, pattern := range extraBlocked {
		re, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		if re.MatchString(cmd) {
			return fmt.Sprintf("命中自定义风险规则 %q", pattern), true
		}
	}
	return "", false
}

type confirmRule struct {
	reason string
	match  func(string) bool
}

var confirmRules = []confirmRule{
	{"删除操作（rm）", func(cmd string) bool { return commandRe("rm").MatchString(cmd) }},
	{"移动或重命名操作（mv）", func(cmd string) bool { return commandRe("mv").MatchString(cmd) }},
	{"输出重定向可能覆盖文件", hasWriteRedirect},
	{"修改文件权限（chmod）", func(cmd string) bool { return commandRe("chmod").MatchString(cmd) }},
	{"修改文件属主（chown）", func(cmd string) bool { return commandRe("chown").MatchString(cmd) }},
	{"结束进程（kill）", func(cmd string) bool { return commandRe("kill").MatchString(cmd) }},
	{"结束进程（killall）", func(cmd string) bool { return commandRe("killall").MatchString(cmd) }},
	{"结束进程（pkill）", func(cmd string) bool { return commandRe("pkill").MatchString(cmd) }},
	{"写入文件（tee）", func(cmd string) bool { return commandRe("tee").MatchString(cmd) }},
	{"写入设备或文件（dd）", func(cmd string) bool { return commandRe("dd").MatchString(cmd) }},
	{"截断文件（truncate）", func(cmd string) bool { return commandRe("truncate").MatchString(cmd) }},
	{"提权执行（sudo）", func(cmd string) bool { return sudoRe.MatchString(cmd) }},
	{"推送代码（git push）", func(cmd string) bool { return gitPushRe.MatchString(cmd) }},
	{"安装或删除软件包", func(cmd string) bool { return packageManagerRe.MatchString(cmd) }},
}

var (
	sudoRe           = regexp.MustCompile(`(^|[;&|]\s*)([A-Za-z_][A-Za-z0-9_]*=\S*\s+)*sudo\s`)
	gitPushRe        = regexp.MustCompile(`\bgit\b[^;|&\n]*\bpush\b`)
	packageManagerRe = regexp.MustCompile(`(?i)\b(apt|apt-get|dnf|yum|pacman|zypper|brew)\s+(install|remove|purge|uninstall|erase|autoremove|upgrade|update|-S\w*|-R\w*)\b|\b(pip|pip3|uv)\s+(install|uninstall)\b|\b(npm|pnpm|yarn)\s+(install|i|add|uninstall|remove|uninstall|update)\b|\bgo\s+(install|get)\b|\bcargo\s+(install|uninstall)\b|\bapk\s+(add|del)\b`)
)

func commandRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[;&|]\s*)(sudo\s+)?` + name + `(\s|$)`)
}

func checkConfirm(cmd string) (Verdict, string) {
	cleaned := stripSafeDevRedirects(cmd)
	for _, rule := range confirmRules {
		if rule.match(cleaned) {
			return Confirm, rule.reason
		}
	}
	return Allow, ""
}

func hasWriteRedirect(cmd string) bool {
	unquoted := stripQuotes(cmd)
	for i := 0; i < len(unquoted); i++ {
		if unquoted[i] != '>' {
			continue
		}
		if i > 0 && unquoted[i-1] == '<' {
			continue
		}
		if i > 0 && unquoted[i-1] == '>' {
			continue
		}
		j := i + 1
		if j < len(unquoted) && unquoted[j] == '>' {
			j++
		}
		for j < len(unquoted) && (unquoted[j] == ' ' || unquoted[j] == '\t') {
			j++
		}
		if j >= len(unquoted) {
			return true
		}
		switch unquoted[j] {
		case '(', '&':
			continue
		}
		if strings.HasPrefix(unquoted[j:], "/dev/null") {
			continue
		}
		return true
	}
	return false
}

func stripQuotes(s string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func riskVerdict(risk string) (Verdict, string) {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "safe":
		return Allow, ""
	case "write":
		return Confirm, "模型标记为修改类操作"
	case "destructive":
		return Confirm, "模型标记为破坏性操作"
	case "":
		return Confirm, "模型未给出风险等级，请确认后再执行"
	default:
		return Confirm, "模型给出的风险等级无法识别，请确认后再执行"
	}
}
