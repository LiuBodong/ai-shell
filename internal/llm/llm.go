package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

type Result struct {
	Command     string `json:"command"`
	Explanation string `json:"explanation"`
	Risk        string `json:"risk"`
}

type Client interface {
	Suggest(ctx context.Context, system, user string) (Result, error)
}

type Options struct {
	APIKey          string
	BaseURL         string
	Model           string
	ReasoningEffort string
	ExtraBody       map[string]any
}

type OpenAIClient struct {
	client          openai.Client
	model           string
	reasoningEffort string
	extraBody       map[string]any
}

func NewOpenAI(opts Options) *OpenAIClient {
	client := openai.NewClient(
		option.WithAPIKey(opts.APIKey),
		option.WithBaseURL(strings.TrimRight(opts.BaseURL, "/")),
		option.WithMaxRetries(0),
	)
	extra := make(map[string]any, len(opts.ExtraBody))
	for k, v := range opts.ExtraBody {
		extra[k] = v
	}
	return &OpenAIClient{
		client:          client,
		model:           opts.Model,
		reasoningEffort: strings.ToLower(strings.TrimSpace(opts.ReasoningEffort)),
		extraBody:       extra,
	}
}

var suggestionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"command":     map[string]any{"type": "string"},
		"explanation": map[string]any{"type": "string"},
		"risk":        map[string]any{"type": "string", "enum": []string{"safe", "write", "destructive"}},
	},
	"required":             []string{"command", "explanation", "risk"},
	"additionalProperties": false,
}

func (c *OpenAIClient) Suggest(ctx context.Context, system, user string) (Result, error) {
	params := openai.ChatCompletionNewParams{
		Model: shared.ChatModel(c.model),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(system),
			openai.UserMessage(user),
		},
		ResponseFormat: openai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
				JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
					Name:   "aishell_suggestion",
					Strict: openai.Bool(true),
					Schema: suggestionSchema,
				},
			},
		},
	}
	if c.reasoningEffort != "" {
		params.ReasoningEffort = shared.ReasoningEffort(c.reasoningEffort)
	}
	reqOpts := c.requestOptions()

	resp, err := c.client.Chat.Completions.New(ctx, params, reqOpts...)
	if err != nil {
		if !isUnsupportedResponseFormat(err) {
			return Result{}, err
		}
		// 兼容不支持 json_schema 的接口：退回普通输出并在本地解析 JSON。
		params.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{}
		resp, err = c.client.Chat.Completions.New(ctx, params, reqOpts...)
		if err != nil {
			return Result{}, err
		}
	}
	if len(resp.Choices) == 0 {
		return Result{}, errors.New("模型没有返回任何内容")
	}
	return ParseResult(resp.Choices[0].Message.Content)
}

func (c *OpenAIClient) requestOptions() []option.RequestOption {
	if len(c.extraBody) == 0 {
		return nil
	}
	keys := make([]string, 0, len(c.extraBody))
	for k := range c.extraBody {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	opts := make([]option.RequestOption, 0, len(keys))
	for _, k := range keys {
		opts = append(opts, option.WithJSONSet(sjsonPath(k), c.extraBody[k]))
	}
	return opts
}

// sjsonPath 转义 sjson 路径中的特殊字符，保证 extra_body 的键作为顶层字段写入。
func sjsonPath(key string) string {
	return strings.NewReplacer(`\`, `\\`, `.`, `\.`, `*`, `\*`, `?`, `\?`).Replace(key)
}

func isUnsupportedResponseFormat(err error) bool {
	var apiErr *openai.Error
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.StatusCode {
	case 400, 404, 422:
		return true
	}
	return false
}

func ParseResult(content string) (Result, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return Result{}, errors.New("模型返回空内容")
	}
	cleaned := StripFence(content)

	var result Result
	if err := json.Unmarshal([]byte(cleaned), &result); err != nil {
		start := strings.Index(cleaned, "{")
		end := strings.LastIndex(cleaned, "}")
		if start < 0 || end <= start {
			return Result{}, fmt.Errorf("模型返回不是合法 JSON: %w", err)
		}
		if err := json.Unmarshal([]byte(cleaned[start:end+1]), &result); err != nil {
			return Result{}, fmt.Errorf("模型返回不是合法 JSON: %w", err)
		}
	}
	normalize(&result)
	return result, nil
}

func normalize(r *Result) {
	r.Command = CleanCommand(r.Command)
	r.Explanation = strings.TrimSpace(r.Explanation)
	r.Risk = strings.ToLower(strings.TrimSpace(r.Risk))
}

func CleanCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	cmd = StripFence(cmd)
	cmd = strings.TrimSpace(cmd)
	if len(cmd) >= 2 && strings.HasPrefix(cmd, "`") && strings.HasSuffix(cmd, "`") {
		cmd = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(cmd, "`"), "`"))
	}
	return cmd
}

func StripFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[idx+1:]
	} else {
		s = strings.TrimPrefix(s, "```")
	}
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
