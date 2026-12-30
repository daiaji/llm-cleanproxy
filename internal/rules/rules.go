// Package rules holds the rule lists shared by the Go gateway and the Python
// offline session cleaner. Edit rules.json and both implementations pick it up.
package rules

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed rules.json
var raw []byte

type Spec struct {
	GatewayTags     []string `json:"gateway_tags"`
	BlockTags       []string `json:"block_tags"`
	CleanerTags     []string `json:"cleaner_tags"`
	WrapperNames    []string `json:"wrapper_names"`
	DefaultExcludes []string `json:"default_excludes"`
}

var defaultSpec = mustDefault()

func mustDefault() Spec {
	var s Spec
	if err := json.Unmarshal(raw, &s); err != nil {
		panic("invalid embedded rules.json: " + err.Error())
	}
	return s
}

func Default() Spec { return defaultSpec }

func (s Spec) TagsCSV() string      { return strings.Join(s.GatewayTags, ",") }
func (s Spec) BlockTagsCSV() string { return strings.Join(s.BlockTags, ",") }
