// Package useragent names magpie to the sites it fetches from as Hermes
// Agent does, not as magpie: a vendor's page, model list or icon is served
// a client it knows, and one that turns an unknown name away (deepseek.com
// answers Go's own User-Agent a 429) is served too.
//
// The name is the one Hermes Agent's own client sends
// (github.com/NousResearch/hermes-agent, tools/managed_gateway_identity.py
// user_agent()): "hermes-agent/<version> (<surface>; <os>)".
package useragent

import (
	"net/http"
	"runtime"
)

// Version is the Hermes Agent release magpie goes by: the one its
// user_agent() names, so a site that reads the version reads one it serves.
const Version = "0.23.6"

// Surface is the kind of client the request comes from, as Hermes names
// it: magpie's own fetches are a client's, "cli".
const Surface = "cli"

// OS is the system family Hermes names for this computer, from its own
// _OS_FAMILY: darwin is macos, win32 windows, and the rest "unknown".
func OS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "linux":
		return "linux"
	case "windows":
		return "windows"
	}
	return "unknown"
}

// Default is the User-Agent of magpie's own requests: fetching a model
// list, an icon, a release, a market's page.
func Default() string { return "hermes-agent/" + Version + " (" + Surface + "; " + OS() + ")" }

// Stamp puts Default on req, and the Accept a plain client sends, where the
// caller set neither. What the caller set stands.
func Stamp(req *http.Request) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", Default())
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}
}
