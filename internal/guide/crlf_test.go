package guide

import (
	"strings"
	"testing"
)

// A binary built from a CRLF checkout must still serve the guide with LF.
func TestTemplateIsLFEvenFromCRLFSource(t *testing.T) {
	if strings.Contains(template, "\r") {
		t.Fatal("the template served to clients contains a carriage return")
	}
	crlf := strings.ReplaceAll(embeddedTemplate, "\r\n", "\n")
	crlf = strings.ReplaceAll(crlf, "\n", "\r\n")
	if got := strings.ReplaceAll(crlf, "\r\n", "\n"); got != template {
		t.Error("normalizing a CRLF copy of the source does not give the served template")
	}
}
