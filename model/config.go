package model

// OrgConfig is what Forward's configuration API says about the login's organization, one read per view of it. Every read is separate and may fail on
// its own (a login without permission for one, an older build); a failed read leaves its map nil and its reason in Errs, so a caller can tell "the
// property is not in the set" from "the set could not be read".
//
// The views are Forward's own (GET /api/config?filter=..., GET /api/global-config):
//   - Effective: every property the build defines, with the value the organization gets (an org override if it has one, else the deployment default).
//   - Configured: the properties the organization holds an explicit row for, even when the row equals the default.
//   - Overridden: the configured ones whose value differs from the deployment default.
//   - NonDefault: the properties whose effective value differs from the value compiled into the build.
//   - Global: the deployment defaults (a global override if one was set, else the compiled default).
//
// What it does not say: who set a value, when, or any per-network or per-user toggle (Forward holds network-level overrides of a few properties
// that no API route returns).
type OrgConfig struct {
	Effective, Configured, Overridden, NonDefault, Global map[string]string
	Errs                                                  map[string]string
}
