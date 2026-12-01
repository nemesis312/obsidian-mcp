package vault

import (
	"strings"
	"testing"
)

// scanFixture is a package that holds every way past the writer scan that
// the security review found, plus a few functions the scan must leave
// alone. Each bypass* function must be reported; each ok* one must not.
const scanFixture = `package fixture

import (
	"io/ioutil"
	"os"
)

type Vault struct{ root *os.Root }
type Other struct{ root *os.Root }

func (v *Vault) checkWritable(rel string) error { return nil }

func writeFileAtomic(r *os.Root, rel string, data []byte) error { return r.WriteFile(rel, data, 0o644) }

func (v *Vault) listedWriter(r *os.Root) {
	if err := v.checkWritable("x"); err != nil {
		return
	}
	r.Remove("x")
}

// ---- bypasses: every one must be reported as an unlisted writer ----

func bypassAlias(r *os.Root)                { rr := r; rr.Remove("x") }
func bypassOtherName(zzz *os.Root)          { zzz.Rename("a", "b") }
func bypassField(v *Vault)                  { v.root.Link("a", "b") }
func bypassMethodValue(r *os.Root)          { f := r.Remove; f("x") }
func bypassMethodExpr(r *os.Root)           { (*os.Root).Remove(r, "x") }
func bypassRootWriteFile(r *os.Root)        { r.WriteFile("x", nil, 0o644) }
func bypassRootMkdir(r *os.Root)            { r.Mkdir("x", 0o755) }
func bypassRootMkdirAll(r *os.Root)         { r.MkdirAll("x", 0o755) }
func bypassRootRemoveAll(r *os.Root)        { r.RemoveAll("x") }
func bypassRootSymlink(r *os.Root)          { r.Symlink("a", "b") }
func bypassRootChmod(r *os.Root)            { r.Chmod("x", 0o600) }
func bypassOpenFileVar(r *os.Root, f int)   { r.OpenFile("x", f, 0o644) }
func bypassOpenFileConst(r *os.Root)        { r.OpenFile("x", os.O_WRONLY, 0o644) }
func bypassOpenFileCreate(r *os.Root)       { r.OpenFile("x", os.O_RDONLY|os.O_CREATE, 0o644) }
func bypassOpenFileValue(r *os.Root)        { f := r.OpenFile; f("x", os.O_RDONLY, 0) }
func bypassOSOpenFile()                     { os.OpenFile("x", os.O_RDWR, 0o644) }
func bypassOSWriteFile()                    { os.WriteFile("x", nil, 0o644) }
func bypassOSRemove()                       { os.Remove("x") }
func bypassOSRemoveAll()                    { os.RemoveAll("x") }
func bypassOSRename()                       { os.Rename("a", "b") }
func bypassOSMkdirAll()                     { os.MkdirAll("x", 0o755) }
func bypassOSCreate()                       { os.Create("x") }
func bypassOSTruncate()                     { os.Truncate("x", 0) }
func bypassOSFuncValue()                    { f := os.Rename; f("a", "b") }
func bypassClosure()                        { func() { os.Remove("x") }() }
func bypassDefer()                          { defer os.Remove("x") }
func bypassIoutil()                         { ioutil.WriteFile("x", nil, 0o644) }
func bypassPrimitiveCall(r *os.Root)        { writeFileAtomic(r, "x", nil) }
func bypassPrimitiveValue(r *os.Root)       { w := writeFileAtomic; w(r, "x", nil) }
func (o *Other) listedWriter(r *os.Root)    { r.Remove("x") }

// ---- listed writers that break the check rule ----

func (v *Vault) orderedWrongWriter(r *os.Root) {
	r.Remove("x")
	if err := v.checkWritable("x"); err != nil {
		return
	}
}

func (v *Vault) discardedWriter(r *os.Root) {
	v.checkWritable("x")
	r.Remove("x")
}

func (v *Vault) blankWriter(r *os.Root) {
	_ = v.checkWritable("x")
	r.Remove("x")
}

func (v *Vault) neverChecksWriter(r *os.Root) { r.Remove("x") }

func (v *Vault) valueRefOfListed(r *os.Root) { f := v.listedWriter; f(r) }

// ---- not writers: the scan must leave them alone ----

func okRead(r *os.Root) {
	r.Stat("x")
	r.Lstat("x")
	r.ReadFile("x")
	r.Readlink("x")
	r.Open("x")
	r.OpenRoot("x")
	r.Name()
	r.Close()
	r.OpenFile("x", os.O_RDONLY, 0)
	os.ReadFile("x")
	os.Stat("x")
}

func (v *Vault) okChecked(r *os.Root) {
	if err := v.checkWritable("x"); err != nil {
		return
	}
	r.Remove("x")
}
`

// fixtureRegistry lists the fixture's legitimate writers.
var fixtureRegistry = map[string]string{
	"writeFileAtomic":             "primitive",
	"(*Vault).listedWriter":       "checks first",
	"(*Vault).orderedWrongWriter": "supposedly checks first",
	"(*Vault).discardedWriter":    "supposedly checks first",
	"(*Vault).blankWriter":        "supposedly checks first",
	"(*Vault).neverChecksWriter":  "supposedly checks first",
	"(*Vault).okChecked":          "checks first",
}

func TestWriterScanFlagsEveryBypass(t *testing.T) {
	s := parseSource(t, scanFixture)
	problems := scan(s, fixtureRegistry)
	joined := "\n" + strings.Join(problems, "\n")

	bypasses := []string{
		"bypassAlias", "bypassOtherName", "bypassField", "bypassMethodValue", "bypassMethodExpr",
		"bypassRootWriteFile", "bypassRootMkdir", "bypassRootMkdirAll", "bypassRootRemoveAll",
		"bypassRootSymlink", "bypassRootChmod", "bypassOpenFileVar", "bypassOpenFileConst",
		"bypassOpenFileCreate", "bypassOpenFileValue", "bypassOSOpenFile", "bypassOSWriteFile",
		"bypassOSRemove", "bypassOSRemoveAll", "bypassOSRename", "bypassOSMkdirAll", "bypassOSCreate",
		"bypassOSTruncate", "bypassOSFuncValue", "bypassClosure", "bypassDefer", "bypassIoutil",
		"bypassPrimitiveCall", "bypassPrimitiveValue",
		"(*Other).listedWriter", // same name as a listed method, another receiver
	}
	for _, name := range bypasses {
		if !strings.Contains(joined, "\n"+name+" writes to the vault but is not in the writers list") {
			t.Errorf("the scan did not report %s as an unlisted writer", name)
		}
	}
	for _, name := range []string{"orderedWrongWriter", "discardedWriter", "blankWriter", "neverChecksWriter"} {
		if !strings.Contains(joined, "\n(*Vault)."+name+" ") {
			t.Errorf("the scan did not report the listed writer %s", name)
		}
	}
	if !strings.Contains(joined, "(*Vault).valueRefOfListed uses the writer (*Vault).listedWriter as a value") {
		t.Error("the scan did not report a method value of a listed writer")
	}
	for _, name := range []string{"okRead", "okChecked", "(*Vault).listedWriter", "writeFileAtomic"} {
		for _, p := range problems {
			if strings.HasPrefix(p, name+" ") {
				t.Errorf("the scan reported %s, which is fine: %s", name, p)
			}
		}
	}
	// One report per fixture function at most; nothing unexpected.
	for _, p := range problems {
		ok := false
		for _, name := range append(bypasses, "orderedWrongWriter", "discardedWriter", "blankWriter", "neverChecksWriter", "valueRefOfListed") {
			ok = ok || strings.Contains(p, name)
		}
		if !ok {
			t.Errorf("unexpected report: %s", p)
		}
	}
}

func TestWriterScanFlagsAWriterHeldInAVariable(t *testing.T) {
	s := parseSource(t, `package fixture

import "os"

var hold = os.Remove

func use() { hold("x") }
`)
	problems := scan(s, nil)
	if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), "used outside a function") {
		t.Errorf("a package variable holding os.Remove was not reported: %q", problems)
	}
}

func TestWriterScanFlagsAStaleEntry(t *testing.T) {
	s := parseSource(t, "package fixture\n\nfunc nothing() {}\n")
	problems := scan(s, map[string]string{"gone": "primitive"})
	if len(problems) != 1 || !strings.Contains(problems[0], "no longer writes") {
		t.Errorf("stale entry: %q", problems)
	}
}
