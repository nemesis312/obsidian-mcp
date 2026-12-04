package tools

import (
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/server"
)

// registrars are the registration functions of the tool files that register
// themselves (see register). RegisterAll runs them after the older Register*
// functions.
var registrars []func(*server.MCPServer, *vault.Vault)

// register adds f to the functions RegisterAll calls. A tool file calls it
// from its own init function:
//
//	func init() { register(registerQueryGraph, registerGetNeighbors) }
//
// so adding a tool never needs an edit in a shared file. Registration order
// does not matter: tools are kept by name.
func register(fs ...func(*server.MCPServer, *vault.Vault)) {
	registrars = append(registrars, fs...)
}

// RegisterAll registers every tool of the server. main and the tests call it,
// so the set of tools is the same everywhere.
func RegisterAll(s *server.MCPServer, v *vault.Vault) {
	RegisterReadTools(s, v)
	RegisterWriteTools(s, v)
	RegisterGraphTools(s, v)
	RegisterTagTools(s, v)
	for _, f := range registrars {
		f(s, v)
	}
}
