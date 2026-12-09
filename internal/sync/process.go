package sync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

var errOutputLimit = errors.New("Git output exceeded its limit")

func (p *GitProvider) run(ctx context.Context, in io.Reader, limit int, args ...string) ([]byte, error) {
	return p.runWithIndex(ctx, in, limit, "", args...)
}

func (p *GitProvider) runWithIndex(ctx context.Context, in io.Reader, limit int, index string, args ...string) ([]byte, error) {
	hooks := filepath.ToSlash(filepath.Join(p.dir, "empty-hooks"))
	flags := []string{
		"-c", "core.hooksPath=" + hooks,
		"-c", "core.askPass=",
		"-c", "credential.helper=",
		"-c", "credential.interactive=false",
		"-c", "http.followRedirects=false",
		"-c", "http.sslVerify=true",
		"-c", "fetch.fsckObjects=true",
		"-c", "transfer.fsckObjects=true",
		"-c", "gc.auto=0",
		"-c", "maintenance.auto=false",
		"-c", "push.followTags=false",
		"-c", "commit.gpgSign=false",
	}
	if p.helper != "" {
		flags = append(flags, "-c", "credential.helper="+p.helper)
	}
	if args[0] != "init" {
		flags = append(flags, "--git-dir="+filepath.Join(p.dir, "objects.git"))
	}
	cmd := exec.CommandContext(ctx, p.git, append(flags, args...)...)
	cmd.Dir = p.dir
	cmd.Env = p.environment()
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = in
	cmd.WaitDelay = 2 * time.Second
	out := limitedOutput{remaining: limit}
	cmd.Stdout = &out
	// Stderr can contain credentials returned by a helper or remote server.
	// Leave it disconnected. The caller only sees stable error categories.
	err := runProcess(ctx, cmd)
	if out.exceeded {
		err = errOutputLimit
	}
	return out.buf.Bytes(), err
}

func (p *GitProvider) environment() []string {
	// No inherited GIT_*, SSH commands/askpass, proxy, or TLS override.
	// User/OS paths are required by OpenSSH, Git for Windows and helpers.
	var env []string
	for _, key := range []string{
		"PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "TMP", "TEMP",
		"SYSTEMROOT", "WINDIR", "USERPROFILE", "HOMEDRIVE", "HOMEPATH",
		"APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "USERNAME", "XDG_RUNTIME_DIR",
		"SSH_AUTH_SOCK", "DBUS_SESSION_BUS_ADDRESS",
	} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	env = append(env,
		"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=Never", "GIT_NO_LAZY_FETCH=1",
		"GIT_ALLOW_PROTOCOL="+p.protocol,
		"GIT_AUTHOR_NAME=Obsidian MCP", "GIT_AUTHOR_EMAIL=obsidian-mcp@localhost",
		"GIT_COMMITTER_NAME=Obsidian MCP", "GIT_COMMITTER_EMAIL=obsidian-mcp@localhost",
	)
	if p.protocol == "ssh" {
		// Fixed command understood by Git for Windows and POSIX Git. Only
		// the operator's default OpenSSH keys/agent and known_hosts apply.
		const ssh = "ssh -F none -o BatchMode=yes -o StrictHostKeyChecking=yes -o UpdateHostKeys=no -o ForwardAgent=no -o ConnectTimeout=10"
		env = append(env, "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh")
	}
	return env
}

type limitedOutput struct {
	buf       bytes.Buffer
	remaining int
	exceeded  bool
}

func (out *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > out.remaining {
		n, _ := out.buf.Write(p[:out.remaining])
		out.remaining = 0
		out.exceeded = true
		return n, errOutputLimit
	}
	out.remaining -= len(p)
	return out.buf.Write(p)
}
