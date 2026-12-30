package rules

import (
	"strings"
	"testing"
)

func TestDefaultRulesLoad(t *testing.T) {
	r := Default()
	if len(r.GatewayTags) == 0 || len(r.BlockTags) == 0 || len(r.CleanerTags) == 0 || len(r.WrapperNames) == 0 {
		t.Fatalf("empty rules: %+v", r)
	}
	if !strings.Contains(r.TagsCSV(), "think") || !strings.Contains(r.BlockTagsCSV(), "thinking") {
		t.Fatalf("tags=%q block=%q", r.TagsCSV(), r.BlockTagsCSV())
	}
	if len(r.DefaultExcludes) == 0 {
		t.Fatal("default excludes missing")
	}
}
