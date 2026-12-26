package model

import (
	"net/url"
	"slices"
	"strings"
)

// UIRoute is one Forward UI page a result can link to: the URL template, its basis and a release. Placeholders in the
// template: <base> is the UI base, <N> a network id, <S> a snapshot id, <Q> a saved query id, <CVE> a CVE id, <D> a device name, <DEF> a
// threat exposure definition id, <P> a path search, <C> a check.
// Basis is "opened" (someone opened it on a live Forward; Release is that build, or "" when it was not recorded) or "source" (read from
// Forward's UI route schemas; Release is the release read). An empty Basis means opened; any other value is read as source, the cautious reading.
// Where a row came from is recorded outside this package.
type UIRoute struct {
	Kind     string
	Template string
	Basis    string
	Release  string
}

// UIRoutes is a route table, one row per kind. A nil table means the shipped one (ShippedUIRoutes); an empty non-nil table has no routes.
type UIRoutes []UIRoute

// UI is what a session knows about the Forward UI: the base a person opens ("" when unknown) and the route table.
type UI struct {
	Base   string
	Routes UIRoutes
}

// UIRef is an object a result names, for a link: its kind and its ids, keyed by the template placeholder name (N, S, Q, CVE, D, DEF, P, C).
type UIRef struct {
	Kind string
	IDs  map[string]string
}

// ShippedUIRoutes is the shipped table. A source row's link says so (its basis), and a result that declares its kind says it has not been opened.
var ShippedUIRoutes = UIRoutes{
	{Kind: "network", Template: "<base>/?/search?networkId=<N>", Basis: "opened"},
	{Kind: "snapshot", Template: "<base>/?/search?networkId=<N>&snapshotId=<S>", Basis: "source", Release: "26.12"},
	{Kind: "nqe_query", Template: "<base>/?/nqe/library?snapshotId=<S>&networkId=<N>&queryId=<Q>", Basis: "opened"},
	{Kind: "cve", Template: "<base>/?/security/vulnerability/cves?networkId=<N>&snapshotId=<S>&cveId=<CVE>", Basis: "source", Release: "26.12"},
	{Kind: "device_vulnerabilities", Template: "<base>/?/security/vulnerability/devices?networkId=<N>&snapshotId=<S>&deviceDetails=<D>", Basis: "opened", Release: "26.11.5-01"},
	// no snapshotId: threat exposure keeps the latest analysis per definition, which may not be the result's snapshot
	{Kind: "threat_exposure", Template: "<base>/?/threat-exposure?networkId=<N>&definitionId=<DEF>", Basis: "source", Release: "26.12"},
}

// FromSource reports whether the row was read from Forward's UI source rather than opened: any Basis but "" and "opened".
func (rt UIRoute) FromSource() bool { return rt.Basis != "" && rt.Basis != "opened" }

// Placeholders are the template's placeholders after <base>, in template order, each once (without the angle brackets).
func (rt UIRoute) Placeholders() []string {
	var out []string
	tpl := strings.TrimPrefix(rt.Template, "<base>")
	for i := 0; i < len(tpl); i++ {
		if tpl[i] != '<' {
			continue
		}
		j := strings.IndexByte(tpl[i:], '>')
		if j <= 0 {
			break
		}
		if p := tpl[i+1 : i+j]; !slices.Contains(out, p) {
			out = append(out, p)
		}
		i += j
	}
	return out
}

// Route is the row for kind.
func (r UIRoutes) Route(kind string) (UIRoute, bool) {
	for _, rt := range r {
		if rt.Kind == kind {
			return rt, true
		}
	}
	return UIRoute{}, false
}

// UILink builds a route's URL from a base and ids; ok is false when the base is empty or an id the template needs is missing.
// An id after the template's first '?' is a query value: a space is %20 (never '+') and a '+' is %2B. An id before it is a path segment, path
// escaped, so '/', '?' and '#' cannot change the URL's shape, and an id of "." or ".." there gives no link. Building a link makes no call to anything.
func UILink(base string, rt UIRoute, ids map[string]string) (string, bool) {
	if base == "" || !strings.HasPrefix(rt.Template, "<base>") {
		return "", false
	}
	tpl := strings.TrimPrefix(rt.Template, "<base>")
	q := strings.Index(tpl, "?")
	var b strings.Builder
	for i := 0; i < len(tpl); {
		if tpl[i] == '<' {
			if j := strings.IndexByte(tpl[i:], '>'); j > 0 {
				id, ok := ids[tpl[i+1:i+j]]
				if !ok || id == "" {
					return "", false
				}
				if q >= 0 && i > q {
					b.WriteString(strings.ReplaceAll(url.QueryEscape(id), "+", "%20"))
				} else {
					if id == "." || id == ".." {
						return "", false // a browser resolves a dot segment, which would move the link to another page
					}
					b.WriteString(url.PathEscape(id))
				}
				i += j + 1
				continue
			}
		}
		b.WriteByte(tpl[i])
		i++
	}
	return base + b.String(), true
}
