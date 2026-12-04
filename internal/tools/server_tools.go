package tools

import (
	"context"
	"sync"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() { register(registerGetServerVersion) }

// versionCheckTimeout bounds the one request check_latest may make. It is the
// checker's own timeout, not the caller's context, so a slow server is cached
// as "timed out" instead of being retried by every call.
const versionCheckTimeout = 3 * time.Second

const howToUpdate = "Download the new release from https://github.com/nemesis312/obsidian-mcp/releases, or run: go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest"

// latestCheck compares a build with the latest release.
type latestCheck func(ctx context.Context, cur update.Info) update.Report

// serverState is what main sets before the tools are registered. Tests that
// never set it see a development build.
var serverState = struct {
	sync.RWMutex
	info     update.Info
	disabled bool
	check    latestCheck
}{
	info: update.Info{Version: "dev", Commit: "none", Date: "unknown", Source: "none"},
	check: func(ctx context.Context, cur update.Info) update.Report {
		return update.Check(ctx, cur, defaultChecker)
	},
}

// defaultChecker keeps its cache for the life of the process. It opens no
// connection until a call asks for one.
var defaultChecker = update.NewChecker(update.WithTimeout(versionCheckTimeout))

// SetBuildInfo sets the version get_server_version reports. main calls it once
// before RegisterAll.
func SetBuildInfo(info update.Info) {
	serverState.Lock()
	serverState.info = info
	serverState.Unlock()
}

// DisableUpdateCheck makes get_server_version answer check_latest=true without
// making any request (main sets it from OBSIDIAN_MCP_NO_UPDATE_CHECK=1).
func DisableUpdateCheck(disabled bool) {
	serverState.Lock()
	serverState.disabled = disabled
	serverState.Unlock()
}

type serverVersionResponse struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	Commit          string `json:"commit"`
	Date            string `json:"date"`
	GoVersion       string `json:"go_version"`
	LatestChecked   bool   `json:"latest_checked"`
	Latest          string `json:"latest,omitempty"`
	UpdateAvailable *bool  `json:"update_available,omitempty"`
	ReleaseURL      string `json:"release_url,omitempty"`
	HowToUpdate     string `json:"how_to_update"`
	Notes           Notes  `json:"notes"`
}

func registerGetServerVersion(s *server.MCPServer, _ *vault.Vault) {
	newReadTool("get_server_version",
		"Get the version of this server: name, version, commit, build date and Go version. "+
			"With check_latest=true it also asks whether a newer release exists. "+
			"That makes one HTTPS request to the GitHub Releases API (through your configured HTTPS proxy, if any; nothing else is contacted), sends no vault data and no note, path, user or machine name, and changes nothing. "+
			"Use check_latest=true only when the user asks about updates, or when a problem may be fixed in a newer version; otherwise leave it false, which makes no request at all. "+
			"Offline, or when the request fails or is switched off, latest is \"unknown\" and a note says why; that is not an error. "+
			"The server never updates itself: when update_available is true, tell the user, who installs the new release (how_to_update says how). "+
			"Returns name, version, commit, date, go_version, latest_checked, how_to_update and notes; with a check also latest, update_available (left out when it cannot be told) and release_url.",
		boolParam("check_latest", "true to make one request to the GitHub Releases API and compare the latest release with this version. Default false: no request.", false),
	).openWorld().add(s, nil, func(ctx context.Context, a *args) *mcp.CallToolResult {
		serverState.RLock()
		info, disabled, check := serverState.info, serverState.disabled, serverState.check
		serverState.RUnlock()

		n := a.Notes()
		resp := serverVersionResponse{
			Name: "obsidian-mcp", Version: info.Version, Commit: info.Commit, Date: info.Date,
			GoVersion: info.GoVersion, HowToUpdate: howToUpdate,
		}
		switch {
		case !a.Bool("check_latest"):
			n.Add("No request was made. Call again with check_latest=true to ask whether a newer release exists.")
		case disabled:
			resp.Latest = "unknown"
			n.Add("update check disabled by OBSIDIAN_MCP_NO_UPDATE_CHECK: no request was made.")
		default:
			rep := check(ctx, info)
			resp.LatestChecked = true
			resp.Latest, resp.UpdateAvailable, resp.ReleaseURL = rep.Latest, rep.UpdateAvailable, rep.ReleaseURL
			if rep.Reason != "" {
				n.Add("Latest release: " + rep.Reason + ".")
			}
			if rep.UpdateAvailable != nil && *rep.UpdateAvailable {
				n.Add("A newer release (" + rep.Latest + ") exists. Tell the user; this server never updates itself.")
			}
		}
		resp.Notes = n
		return jsonResult(resp)
	})
}
