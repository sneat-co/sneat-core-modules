// Copyright 2026 Sneat.app

package aicloud

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/strongo/aichat/ai"
)

// The variables that configure the model table. They follow the existing
// AI_CLOUD_* names: AI_CLOUD_CHAT_MODEL is the router-wide default, as it is for
// a router with one upstream.
const (
	// EnvModels is the model table: entries "<model id>:<provider>:<class>"
	// separated by ";" (or ",", or white space), for example
	// "deepseek-chat:deepseek:fast;gpt-x-mini:openai:fast". ";" is the separator
	// to use where a deploy step joins variables with commas and so cannot carry
	// one. The provider and the class are the last two fields, so a model ID may
	// itself contain ":". Unset, the host keeps its router with one upstream.
	EnvModels = "AI_CLOUD_MODELS"
	// EnvChatModel is the default model of every product that names none.
	EnvChatModel = "AI_CLOUD_CHAT_MODEL"
)

// Per-product variables are AI_CLOUD_<PRODUCT>_<suffix>, with the product
// upper-cased and every character that is not a letter or digit replaced by "_".
const (
	// EnvSuffixChatModel is the product's default model.
	EnvSuffixChatModel = "CHAT_MODEL"
	// EnvSuffixModels is the product's list of allowed models: IDs separated by
	// ";" (or ",", or white space). Unset: the product's default only.
	EnvSuffixModels = "MODELS"
	// EnvSuffixMaxInputTokens is the product's per-call input ceiling. Unset: none;
	// 0 is refused.
	EnvSuffixMaxInputTokens = "MAX_INPUT_TOKENS"
	// EnvSuffixMaxOutputTokens is the product's per-call output ceiling. Unset:
	// none; 0 is refused.
	EnvSuffixMaxOutputTokens = "MAX_OUTPUT_TOKENS"
)

// ProductEnvName is the variable that carries suffix for product.
func ProductEnvName(product, suffix string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return '_'
	}, product)
	return "AI_CLOUD_" + name + "_" + suffix
}

// TableConfigFromEnv reads the model table and the per-product settings of the
// given products through getenv (a seam: pass os.Getenv). providers is what the
// host built from the keys it has: an entry for every provider it knows, nil for
// one it has no key for (see TableConfig.Providers). ok is false when EnvModels is unset, which
// means the host keeps NewRouter and nothing changes. A value that cannot be
// read is an error, never silently ignored: these settings decide which provider
// is paid.
func TableConfigFromEnv(getenv func(string) string, providers map[string]ai.LLMProvider, products []string) (cfg TableConfig, ok bool, err error) {
	raw := strings.TrimSpace(getenv(EnvModels))
	if raw == "" {
		return TableConfig{}, false, nil
	}
	models, err := ParseModelTable(raw)
	if err != nil {
		return TableConfig{}, true, fmt.Errorf("%s: %w", EnvModels, err)
	}
	if strings.TrimSpace(getenv(EnvChatModel)) == "" {
		return TableConfig{}, true, fmt.Errorf("%s is required when %s is set (the default model of every product that names none)", EnvChatModel, EnvModels)
	}
	cfg = TableConfig{
		Providers:    providers,
		Models:       models,
		DefaultModel: strings.TrimSpace(getenv(EnvChatModel)),
		Products:     make(map[string]ProductPolicy, len(products)),
	}
	for _, product := range products {
		policy, err := productPolicyFromEnv(getenv, product)
		if err != nil {
			return TableConfig{}, true, err
		}
		cfg.Products[product] = policy
	}
	return cfg, true, nil
}

func productPolicyFromEnv(getenv func(string) string, product string) (ProductPolicy, error) {
	var p ProductPolicy
	p.DefaultModel = strings.TrimSpace(getenv(ProductEnvName(product, EnvSuffixChatModel)))
	p.AllowedModels = splitList(getenv(ProductEnvName(product, EnvSuffixModels)))
	var err error
	if p.MaxInputTokens, err = envCeiling(getenv, ProductEnvName(product, EnvSuffixMaxInputTokens)); err != nil {
		return p, err
	}
	if p.MaxOutputTokens, err = envCeiling(getenv, ProductEnvName(product, EnvSuffixMaxOutputTokens)); err != nil {
		return p, err
	}
	return p, nil
}

// envCeiling reads a positive integer; unset is 0, which means no ceiling. An
// explicit 0 is refused: a limit of nothing admits nothing and must not be read
// as "no limit".
func envCeiling(getenv func(string) string, name string) (int, error) {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: %q is not a whole number above zero", name, v)
	}
	if n == 0 {
		return 0, fmt.Errorf("%s: 0 is not a ceiling; leave the variable unset for none", name)
	}
	return n, nil
}

// ParseModelTable parses the value of EnvModels.
func ParseModelTable(s string) ([]ModelSpec, error) {
	var out []ModelSpec
	for _, entry := range splitList(s) {
		parts := strings.Split(entry, ":")
		if len(parts) < 3 {
			return nil, fmt.Errorf("entry %q: want <model id>:<provider>:<class>", entry)
		}
		n := len(parts)
		out = append(out, ModelSpec{
			ID:       strings.TrimSpace(strings.Join(parts[:n-2], ":")),
			Provider: strings.ToLower(strings.TrimSpace(parts[n-2])),
			Class:    strings.ToLower(strings.TrimSpace(parts[n-1])),
		})
	}
	return out, nil
}

// splitList splits a list separated by commas, semicolons or white space,
// dropping empty entries. A model ID or a provider name contains none of these.
func splitList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return nil
	}
	return fields
}
