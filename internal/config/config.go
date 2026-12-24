package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	DefaultBaseURL   = "https://api.deepseek.com/v1"
	DefaultModel     = "deepseek-chat"
	DefaultAPIKeyEnv = "DEEPSEEK_API_KEY"
	DefaultTimeoutMS = 3000
	DefaultLanguage  = "zh"
)

type LLM struct {
	BaseURL         string         `toml:"base_url"`
	Model           string         `toml:"model"`
	APIKeyEnv       string         `toml:"api_key_env"`
	TimeoutMS       int            `toml:"timeout_ms"`
	ReasoningEffort string         `toml:"reasoning_effort"`
	ExtraBody       map[string]any `toml:"extra_body"`
}

type Behavior struct {
	Language    string `toml:"language"`
	AutoExecute bool   `toml:"auto_execute"`
}

type Security struct {
	ExtraBlocked []string `toml:"extra_blocked"`
}

type Config struct {
	LLM      LLM      `toml:"llm"`
	Behavior Behavior `toml:"behavior"`
	Security Security `toml:"security"`
}

type Loaded struct {
	Config Config
	Path   string
	Exists bool
}

func Default() Config {
	return Config{
		LLM: LLM{
			BaseURL:   DefaultBaseURL,
			Model:     DefaultModel,
			APIKeyEnv: DefaultAPIKeyEnv,
			TimeoutMS: DefaultTimeoutMS,
		},
		Behavior: Behavior{
			Language:    DefaultLanguage,
			AutoExecute: false,
		},
	}
}

func Path() (string, error) {
	if p := strings.TrimSpace(os.Getenv("AISHELL_CONFIG")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("无法确定用户配置目录: %w", err)
	}
	return filepath.Join(dir, "aishell", "config.toml"), nil
}

func Load() (Loaded, error) {
	path, err := Path()
	if err != nil {
		return Loaded{}, err
	}
	cfg := Default()
	exists := false
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		exists = true
		if err := toml.Unmarshal(data, &cfg); err != nil {
			return Loaded{}, fmt.Errorf("解析配置文件 %s 失败: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return Loaded{}, fmt.Errorf("读取配置文件 %s 失败: %w", path, err)
	}
	if err := applyEnv(&cfg); err != nil {
		return Loaded{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Loaded{}, err
	}
	return Loaded{Config: cfg, Path: path, Exists: exists}, nil
}

func applyEnv(cfg *Config) error {
	if v := strings.TrimSpace(os.Getenv("AISHELL_BASE_URL")); v != "" {
		cfg.LLM.BaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("AISHELL_MODEL")); v != "" {
		cfg.LLM.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("AISHELL_API_KEY_ENV")); v != "" {
		cfg.LLM.APIKeyEnv = v
	}
	if v := strings.TrimSpace(os.Getenv("AISHELL_TIMEOUT_MS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("AISHELL_TIMEOUT_MS 必须是正整数，当前值: %q", v)
		}
		cfg.LLM.TimeoutMS = n
	}
	if v := strings.TrimSpace(os.Getenv("AISHELL_REASONING_EFFORT")); v != "" {
		cfg.LLM.ReasoningEffort = v
	}
	if raw := strings.TrimSpace(os.Getenv("AISHELL_EXTRA_BODY")); raw != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(raw), &extra); err != nil {
			return fmt.Errorf("AISHELL_EXTRA_BODY 不是合法 JSON: %w", err)
		}
		if extra == nil {
			return errors.New("AISHELL_EXTRA_BODY 必须是 JSON 对象")
		}
		if cfg.LLM.ExtraBody == nil {
			cfg.LLM.ExtraBody = make(map[string]any, len(extra))
		}
		for k, v := range extra {
			cfg.LLM.ExtraBody[k] = v
		}
	}
	cfg.LLM.ReasoningEffort = strings.ToLower(strings.TrimSpace(cfg.LLM.ReasoningEffort))
	return nil
}

var validReasoningEfforts = map[string]bool{
	"": true, "none": true, "minimal": true, "low": true,
	"medium": true, "high": true, "xhigh": true, "max": true,
}

var reservedExtraBodyKeys = map[string]bool{
	"model": true, "messages": true, "response_format": true, "reasoning_effort": true,
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.LLM.BaseURL) == "" {
		return errors.New("llm.base_url 不能为空")
	}
	u, err := url.Parse(c.LLM.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("llm.base_url 不是合法的 http(s) 地址: %q", c.LLM.BaseURL)
	}
	if strings.TrimSpace(c.LLM.Model) == "" {
		return errors.New("llm.model 不能为空")
	}
	if c.LLM.TimeoutMS <= 0 {
		return fmt.Errorf("llm.timeout_ms 必须大于 0，当前值: %d", c.LLM.TimeoutMS)
	}
	if !validReasoningEfforts[strings.ToLower(strings.TrimSpace(c.LLM.ReasoningEffort))] {
		return fmt.Errorf("llm.reasoning_effort 无效: %q（可选 none/minimal/low/medium/high/xhigh/max，或留空）", c.LLM.ReasoningEffort)
	}
	for key := range c.LLM.ExtraBody {
		if reservedExtraBodyKeys[key] {
			return fmt.Errorf("llm.extra_body 不能包含保留字段 %q", key)
		}
	}
	if len(c.LLM.ExtraBody) > 0 {
		if _, err := json.Marshal(c.LLM.ExtraBody); err != nil {
			return fmt.Errorf("llm.extra_body 无法序列化为 JSON: %w", err)
		}
	}
	for _, pattern := range c.Security.ExtraBlocked {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("security.extra_blocked 中的正则 %q 无效: %w", pattern, err)
		}
	}
	return nil
}

// ResolveAPIKey 返回密钥和来源的环境变量名。AISHELL_API_KEY 优先级最高。
func (c Config) ResolveAPIKey() (key string, source string) {
	if v := strings.TrimSpace(os.Getenv("AISHELL_API_KEY")); v != "" {
		return v, "AISHELL_API_KEY"
	}
	envName := strings.TrimSpace(c.LLM.APIKeyEnv)
	if envName == "" {
		envName = DefaultAPIKeyEnv
	}
	return strings.TrimSpace(os.Getenv(envName)), envName
}

const initTemplate = `# aishell 配置文件
#
# 环境变量优先级高于本文件：
#   AISHELL_API_KEY       直接指定密钥（优先于 api_key_env）
#   AISHELL_BASE_URL      覆盖接口地址
#   AISHELL_MODEL         覆盖模型名
#   AISHELL_API_KEY_ENV   覆盖 api_key_env
#   AISHELL_TIMEOUT_MS    覆盖超时毫秒数
#   AISHELL_REASONING_EFFORT 覆盖 reasoning_effort
#   AISHELL_EXTRA_BODY    追加/覆盖 extra_body 的 JSON 对象，例如 '{"chat_template_kwargs":{"enable_thinking":false}}'
#   AISHELL_CONFIG        指定配置文件路径

[llm]
base_url    = "https://api.deepseek.com/v1"
model       = "deepseek-chat"
# 只写保存密钥的环境变量名，不要把密钥本身写进本文件
api_key_env = "DEEPSEEK_API_KEY"
# 单次请求超时，单位毫秒
timeout_ms  = 3000
# 思考强度：none / minimal / low / medium / high / xhigh / max；留空表示不传，由模型或代理决定
# reasoning_effort = "low"

# 透传到请求体的额外顶层参数；不能覆盖 model / messages / response_format / reasoning_effort
# 例如关闭 Qwen 的思考：
# [llm.extra_body]
# chat_template_kwargs = { enable_thinking = false }

[behavior]
language     = "zh"
auto_execute = false

[security]
# 追加的强制拦截正则（RE2 语法），任意一条匹配即拦截
extra_blocked = []
`

func Init(force bool) (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}
	if !force {
		if _, err := os.Stat(path); err == nil {
			return "", fmt.Errorf("配置文件已存在: %s（使用 --force 覆盖）", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("检查配置文件失败: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := os.WriteFile(path, []byte(initTemplate), 0o600); err != nil {
		return "", fmt.Errorf("写入配置文件失败: %w", err)
	}
	return path, nil
}
