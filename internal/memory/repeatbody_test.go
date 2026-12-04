package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

func TestRepeatsBody(t *testing.T) {
	s := memory.Save{Project: "p", Title: "T", Type: "source", Content: "## Head\nline\n```\nopen", DerivedFrom: []string{"A"}, Related: []string{"R"}}
	_, content, err := memory.PlanCreate(s, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	_, _, end, _ := markdown.FrontmatterSpan(content)
	body := content[end:]
	if !memory.RepeatsBody(body, s.Content) || !memory.RepeatsBody(body, "  "+s.Content+"\n") {
		t.Errorf("the content written at create is not a repeat of itself:\n%s", body)
	}
	if memory.RepeatsBody(body, "other") || memory.RepeatsBody(body, "") || memory.RepeatsBody(body, "line") {
		t.Error("different content reported as a repeat")
	}
	if memory.RepeatsBody(body+"\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nx\n", s.Content) {
		t.Error("with ## Updates present only the last entry counts")
	}
	if memory.RepeatsBody(strings.Replace(body, "line", "edited", 1), s.Content) {
		t.Error("a body a human edited is not a repeat")
	}
	if !memory.RepeatsBody(strings.ReplaceAll(body, "\n", "\r\n"), s.Content) {
		t.Error("CRLF body")
	}
}
