package markdown

import (
	"strings"
	"testing"
)

// CodeScan must agree with MaskCode on whether an offset is code.
func TestCodeScanAgreesWithMaskCode(t *testing.T) {
	const m = "MARK"
	files := []string{
		m + "\n",
		"```\n" + m + "\n```\n" + m + "\n",
		"~~~\n" + m + "\n",
		"see `" + m + "` and\n" + m + "\n",
		"``a " + m + " ``\n" + m,
		"`unmatched " + m + "\n" + m + "\n",
		"    indented " + m + "\n",
		"```x `y`\n" + m + "\n",
		"a\r\n```\r\n" + m + "\r\n```\r\n" + m + "\r\n",
	}
	for _, f := range files {
		var at []int
		for i := 0; ; {
			j := strings.Index(f[i:], m)
			if j < 0 {
				break
			}
			at = append(at, i+j)
			i += j + len(m)
		}
		masked := MaskCode(f)
		in, open := CodeScan(f, at)
		for k, off := range at {
			if want := masked[off:off+len(m)] != m; in[k] != want {
				t.Errorf("%q offset %d: in code = %v, MaskCode says %v", f, off, in[k], want)
			}
		}
		if _, o := CodeScan(f, nil); o != open {
			t.Errorf("%q: open fence differs between calls", f)
		}
	}
	if _, open := CodeScan("a\n```\nb\n", nil); !open {
		t.Error("an unclosed fence must be reported")
	}
	if _, open := CodeScan("a\n```\nb\n```\n", nil); open {
		t.Error("a closed fence is not open")
	}
}
