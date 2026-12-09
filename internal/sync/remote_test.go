package sync

import "testing"

func TestSyncGitSettings(t *testing.T) {
	for _, raw := range []string{
		"https://example.invalid/repo.git", "https://host.example.:8443/team/repo.git",
		"ssh://git@example.invalid:2222/team/repo.git", "ssh://192.0.2.1/team/repo.git",
		"ssh://git@[2001:db8::1]:2222/memory.git",
	} {
		if !ValidRemote(raw) {
			t.Errorf("rejected valid URL %q", raw)
		}
	}
	for _, raw := range []string{
		"git@example.invalid:repo.git", "file:///repo.git", "ext::git", "http://example.invalid/repo",
		"https:///repo", "https://example.invalid", "https://example.invalid:/repo", "https://example.invalid:0/repo",
		"https://example.invalid:65536/repo", "https://[bogus]/repo", "https://[192.0.2.1]/repo",
		"https://example.invalid/repo//x", "https://example.invalid/../repo", "https://example.invalid/%2e%2e/repo",
		"https://example.invalid/repo#", "ssh://-git@example.invalid/repo", "ssh://git@example.invalid/~repo",
	} {
		if ValidRemote(raw) {
			t.Errorf("accepted invalid URL %q", raw)
		}
	}
	for _, name := range []string{"main", "sync/alpha-1", "ob.team/_shared"} {
		if !ValidBranch(name) {
			t.Errorf("rejected valid branch %q", name)
		}
	}
	for _, name := range []string{"", "HEAD", "refs/heads/main", "-main", "a//b", ".private/x", "x.lock/y",
		"a..b", "end.", "@{-1}", "main:other", "team/*", "a\\b", "a\nb", "a b"} {
		if ValidBranch(name) {
			t.Errorf("accepted invalid branch %q", name)
		}
	}
}
