// Package garp resolves whether a Layer 2 bridge accepts gratuitous ARP.
package garp

import (
	"os"
	"strings"
	"sync"

	"github.com/go-logr/logr"
)

// Env overrides the agent default for every bridge: "always" or "never".
const Env = "NWOP_L2_ACCEPT_GARP"

// policyVersion names the gratuitous ARP rendering of the agents. Change it
// when the rendering of an unchanged NodeNetworkConfig changes.
const policyVersion = "garp/v1"

var warnOnce sync.Once

// AppliedStateID identifies the policy version and the effective Env
// override, for common.ReconcilerOptions.AppliedStateID: when either changes,
// the agent applies an unchanged NodeNetworkConfig again after its restart.
func AppliedStateID() string {
	v := os.Getenv(Env)
	if v != "always" && v != "never" {
		v = "" // unknown values are ignored like an unset Env
	}
	return policyVersion + " " + Env + "=" + v
}

// Resolve returns the setting for one bridge. A network that opts in always
// accepts; otherwise the override in appliedStateID decides, which is the
// AppliedStateID of the configuration to render. It is not read from Env here,
// so that a restored configuration keeps the override it was applied with.
// An ID without an override belongs to a release that always accepted.
// nil means no override, and the agent default applies.
func Resolve(networkOptIn bool, appliedStateID string, logger logr.Logger) *bool {
	warnOnce.Do(func() {
		if v := os.Getenv(Env); v != "" && v != "always" && v != "never" {
			logger.Info("WARNING: ignoring unknown value, using the agent default",
				"variable", Env, "value", v, "allowed", "always, never")
		}
	})

	accept, reject := true, false
	if networkOptIn {
		return &accept
	}
	for _, field := range strings.Fields(appliedStateID) {
		switch field {
		case Env + "=always":
			return &accept
		case Env + "=never":
			return &reject
		case Env + "=":
			return nil
		}
	}
	return &accept
}
