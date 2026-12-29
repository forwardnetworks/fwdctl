package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// routingInput is inspect-bgp-neighbors' routing option: Forward's routing app (prefix search, trace, details, per-device prefix info, installed prefixes) as a read. It answers "where does this prefix come from, who accepts or rejects it, and why".
type routingInput struct {
	// View: search (default), trace, details, device or installed.
	View           string         `json:"view"`
	Prefix         string         `json:"prefix"`
	Router         *routingNode   `json:"router"`          // the device (and VRF) to trace or explain
	OriginatedFrom *routingOrigin `json:"originated_from"` // the origin; trace and details take it from the search when absent
	Outcome        string         `json:"outcome"`         // search filter, and trace: the outcome to follow; taken from the search when absent
	Path           int            `json:"path"`            // details: which trace path (0 is the first)
	Hop            *int           `json:"hop"`             // details: which hop of that path (the last, the router, by default)
	Device         string         `json:"device"`          // device and installed
	Vendors        []string       `json:"vendors"`         // installed: lowercase vendor-OS names such as cisco_ios
	Limit          int            `json:"limit"`           // installed
}

type routingNode struct {
	Device string `json:"device"`
	VRF    string `json:"vrf"`
}

// routingOrigin is where a route starts: a device VRF, by one protocol.
type routingOrigin struct {
	routingNode
	Protocol string `json:"protocol"` // taken from a search when absent
}

func parseRouting(raw json.RawMessage) (routingInput, bool, error) {
	var probe struct {
		Routing    *routingInput   `json:"routing"`
		Advertised json.RawMessage `json:"advertised"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return routingInput{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if probe.Routing == nil {
		return routingInput{}, false, nil
	}
	if len(probe.Advertised) > 0 && string(probe.Advertised) != "null" {
		return routingInput{}, false, fmt.Errorf("%w: routing and advertised are two different questions; give one", ErrInvalidInput)
	}
	r := *probe.Routing
	r.View, r.Outcome = strings.ToLower(strings.TrimSpace(r.View)), strings.TrimSpace(r.Outcome)
	if r.View == "" {
		r.View = "search"
	}
	switch r.View {
	case "search", "trace", "details", "device", "installed":
	default:
		return routingInput{}, false, fmt.Errorf("%w: routing.view must be search, trace, details, device or installed", ErrInvalidInput)
	}
	if r.View != "installed" {
		if p, err := netip.ParsePrefix(strings.TrimSpace(r.Prefix)); err != nil {
			return routingInput{}, false, fmt.Errorf("%w: routing.prefix must be a CIDR prefix such as 10.9.0.0/24", ErrInvalidInput)
		} else {
			r.Prefix = p.Masked().String()
		}
	}
	if r.OriginatedFrom != nil && strings.TrimSpace(r.OriginatedFrom.Device) == "" {
		return routingInput{}, false, fmt.Errorf("%w: routing.originated_from needs a device (and its vrf if not default)", ErrInvalidInput)
	}
	switch r.View {
	case "trace", "details":
		if r.Router == nil || strings.TrimSpace(r.Router.Device) == "" {
			return routingInput{}, false, fmt.Errorf("%w: routing view %s needs routing.router (the device to explain, and its vrf if not default)", ErrInvalidInput, r.View)
		}
	case "device":
		if strings.TrimSpace(r.Device) == "" {
			return routingInput{}, false, fmt.Errorf("%w: routing view device needs routing.device", ErrInvalidInput)
		}
	case "installed":
		if (strings.TrimSpace(r.Device) == "") == (len(r.Vendors) == 0) {
			return routingInput{}, false, fmt.Errorf("%w: routing view installed needs routing.device or routing.vendors (one of them, not both)", ErrInvalidInput)
		}
	}
	return r, true, nil
}

func (n routingNode) dv() domain.DeviceVRF {
	return domain.DeviceVRF{Device: strings.TrimSpace(n.Device), VRF: firstNonEmpty(strings.TrimSpace(n.VRF), "default")}
}

// question is what the input asks of a search or a trace.
func (r routingInput) question() prefixQuestion {
	ask := prefixQuestion{prefix: r.Prefix, outcome: r.Outcome}
	if r.Router != nil {
		router := r.Router.dv()
		ask.router = &router
	}
	if r.OriginatedFrom != nil {
		at := r.OriginatedFrom.dv()
		ask.origin = &domain.DeviceVRFProtocol{Device: at.Device, VRF: at.VRF, Protocol: strings.TrimSpace(r.OriginatedFrom.Protocol)}
	}
	return ask
}

const maxRoutingDevices = 50

// routingLimits are the limits of every routing answer, with the routes it was read from when anything was read.
func routingLimits(read string) []string {
	preview := "Forward's routing app is a preview route, and its answers can change between builds"
	if read != "" {
		preview += fmt.Sprintf("; this answers about BGP only (read from the %s routes)", read)
	}
	return []string{preview,
		"it needs the network ADMIN role (the operation BGP_PREFIX_SEARCH, RP_PREFIX_SEARCH on newer builds; an OPERATOR is refused with 403), the organization property PREDICT_MODELING, and a snapshot processed to the creation stage",
	}
}

// bgpRouting is inspect-bgp-neighbors with routing. Everything is a read (the search and trace calls are POSTs that change nothing).
func bgpRouting(ctx context.Context, s session.Session, in inspectBGPNeighborsInput, r routingInput, sid string, cx result.Context) (result.Result, error) {
	q := &prefixRoutes{api: s.API(), network: in.NetworkID, snapshot: sid}
	a := &routingAnswer{detail: map[string]any{"view": r.View, "snapshot_id": sid}}
	if r.Prefix != "" {
		a.detail["prefix"] = r.Prefix
	}
	var err error
	switch r.View {
	case "search":
		err = a.search(ctx, q, r)
	case "trace", "details":
		err = a.trace(ctx, q, r)
	case "device":
		err = a.device(ctx, q, r)
	case "installed":
		err = a.installed(ctx, q, r)
	}
	a.givenOrigin(q, r)
	limits := append(routingLimits(q.read), a.limits...)
	unknown := func(finding string, why ...string) (result.Result, error) {
		return result.NewUnknown(inspectBGPNeighborsName, finding, cx, append(limits, why...), result.Options{NextActions: []string{"inspect-bgp-neighbors"}})
	}
	var open *routingUnknown
	var missing *routeNotServed
	switch {
	case err == nil:
	case errors.As(err, &open):
		return unknown(open.finding, open.why)
	case errors.As(err, &missing):
		return unknown(fmt.Sprintf("This Forward build does not serve %s, so nothing is known from here", strings.Join(missing.tried, " or ")),
			"the build answered \"No endpoint\" for "+strings.Join(missing.tried, " and ")+"; that says nothing about the prefix or the device")
	case errors.Is(err, domain.ErrRoutingLookup):
		return unknown("Forward could not resolve that in this snapshot: "+err.Error(),
			"the lookup matched nothing (a device Forward has no model for, a node from another snapshot, or a stale route set); nothing is known from this answer")
	default:
		if res, ok := denialResult(inspectBGPNeighborsName, err, cx, "the routing app"); ok {
			res.Limits = append(res.Limits, a.limits...)
			return res, nil
		}
		return result.Result{}, err
	}
	a.detail["routes"] = q.read
	return result.Build(inspectBGPNeighborsName, result.OK, a.finding+fmt.Sprintf(" (snapshot %s)", sid), result.Deterministic, cx, result.Options{Limits: limits,
		Evidence: []result.Evidence{result.NewEvidence(result.EvState, "routingApp", &sid, a.detail, "")}, NextActions: []string{"verify-change", "investigate-reachability"}})
}

// routingUnknown is an answer that Forward gave and that settles nothing: what is not known, and why.
type routingUnknown struct{ finding, why string }

func (u *routingUnknown) Error() string { return u.finding }

// routingAnswer is what a view found.
type routingAnswer struct {
	detail  map[string]any
	finding string
	limits  []string
}

func (a *routingAnswer) limit(format string, args ...any) {
	a.limits = append(a.limits, fmt.Sprintf(format, args...))
}

// protocolOfOrigin finds the protocol of an origin that was given without one, from a search that does not name it. The rp routes need it; the answer is nil when no search was needed or the build has
// only the bgp routes, which take an origin without a protocol.
func (a *routingAnswer) protocolOfOrigin(ctx context.Context, q *prefixRoutes, ask *prefixQuestion) (*prefixSearch, error) {
	if ask.origin == nil || ask.origin.Protocol != "" {
		return nil, nil
	}
	asked := *ask
	asked.origin = nil
	found, served, err := q.searchOrigins(ctx, asked)
	if err != nil || !served {
		return nil, err
	}
	if err := found.nothing(asked, q.snapshot); err != nil {
		return nil, err
	}
	var protocols []string
	for _, o := range found.origins {
		if strings.EqualFold(o.Device, ask.origin.Device) && o.VRF == ask.origin.VRF {
			protocols = addProtocol(protocols, o.Protocol)
		}
	}
	switch {
	case len(protocols) == 1 && protocols[0] == noProtocol:
		return nil, withoutName([]domain.DeviceVRFProtocol{*ask.origin}, ask.prefix)
	case len(protocols) == 1:
	case len(protocols) == 0:
		return nil, &routingUnknown{fmt.Sprintf("%s is not among the origins Forward found for %s%s", originName(*ask.origin), ask.prefix, asked.narrowed()),
			"the origins found for that question: " + nameOrigins(found.origins, "none") + "; check routing.originated_from, or give its protocol to ask about it all the same"}
	default:
		return nil, &routingUnknown{fmt.Sprintf("%s originates %s by more than one protocol: %s", originName(*ask.origin), ask.prefix, strings.Join(protocols, ", ")),
			"each is an origin of its own; give routing.originated_from.protocol to choose one"}
	}
	origin := *ask.origin
	origin.Protocol, ask.origin = protocols[0], &origin
	a.limit("the protocol of the given origin (%s) was taken from the search; give routing.originated_from.protocol to ask about another", origin.Protocol)
	return found, nil
}

// withoutName is the origins that the rp routes cannot be asked about, since Forward named no protocol for them.
func withoutName(origins []domain.DeviceVRFProtocol, prefix string) error {
	return &routingUnknown{fmt.Sprintf("Forward named no protocol for the origin of %s: %s", prefix, nameOrigins(origins, "")),
		"this build's routes need the protocol of an origin, so it was not asked about; give it in routing.originated_from.protocol"}
}

// givenOrigin is the limits that an origin of the input brings to any answer, also to one that settles nothing: Forward starts from whatever device is named. An origin given without a protocol is
// asked about on the rp routes only after a search listed it, so nothing is left to say of it there.
func (a *routingAnswer) givenOrigin(q *prefixRoutes, r routingInput) {
	if r.OriginatedFrom == nil || q.family == "" || q.read == "" {
		return
	}
	ask := r.question()
	protocol := ask.origin.Protocol
	if protocol == "" && q.family == rpFamily {
		return
	}
	ask = q.sent(ask)
	if ask.origin.Protocol != protocol {
		a.limit("this build's bgp routes take no protocol for an origin: the given one (%s) was not used", protocol)
	}
	a.limit("Forward does not check that the given origin %s originates the prefix: it starts from whatever device is named", originName(*ask.origin))
}

func originOut(o domain.DeviceVRFProtocol, source string) map[string]any {
	out := map[string]any{"device": o.Device, "vrf": o.VRF, "protocol": o.Protocol}
	if source != "" {
		out["source"] = source
	}
	return out
}

// entersHere is the limit for origins that can be where a route from outside enters the model.
func (a *routingAnswer) entersHere(origins ...domain.DeviceVRFProtocol) {
	learned := slices.DeleteFunc(slices.Clone(origins), func(o domain.DeviceVRFProtocol) bool {
		return o.Protocol != "" && !strings.EqualFold(o.Protocol, bgpProtocol)
	})
	if len(learned) > 0 {
		a.limit("a BGP origin may have learned the prefix from a neighbor outside the snapshot, so it need not be the source: %s", nameOrigins(learned, ""))
	}
}

func (a *routingAnswer) search(ctx context.Context, q *prefixRoutes, r routingInput) error {
	ask := r.question()
	if _, err := a.protocolOfOrigin(ctx, q, &ask); err != nil {
		return err
	}
	res, err := q.search(ctx, ask)
	if err != nil {
		return err
	}
	ask = q.sent(ask)
	a.limits = append(a.limits, res.leftOut()...)
	if err := res.nothing(ask, q.snapshot); err != nil {
		return err
	}
	from, source := "originated at "+nameOrigins(res.origins, ""), ""
	switch {
	case ask.origin != nil:
		a.detail["originated_from"] = originOut(*ask.origin, "as given")
		from, source = "from "+nameOrigins(res.origins, originName(*ask.origin))+", the origin as given", "as given"
	case len(res.origins) == 0:
		from = "Forward named no origin"
	}
	origins := make([]map[string]any, 0, len(res.origins))
	for _, o := range res.origins {
		origins = append(origins, originOut(o, source))
	}
	a.detail["origin"] = origins
	a.entersHere(res.origins...)
	if ask.narrowed() != "" {
		a.limit("this is what Forward has for %s%s: other devices and origins may exist", ask.prefix, ask.narrowed())
	}
	if ask.router == nil && len(res.origins) > 1 {
		a.reachOthers(res.origins)
	}
	a.finding = fmt.Sprintf("Prefix %s: %s; %s", r.Prefix, from, firstNonEmpty(a.byOutcome(res), "no device was listed"))
	return nil
}

// reachOthers is the limit for origins that are not BGP when no router was named: Forward lists an origin that only routers of another protocol learned from.
func (a *routingAnswer) reachOthers(origins []domain.DeviceVRFProtocol) {
	foreign := slices.DeleteFunc(slices.Clone(origins), func(o domain.DeviceVRFProtocol) bool {
		return o.Protocol == "" || strings.EqualFold(o.Protocol, bgpProtocol)
	})
	if len(foreign) > 0 {
		a.limit("an origin that is not BGP may only reach routers of other protocols: %s; give routing.router to see the origins of one router", nameOrigins(foreign, ""))
	}
}

// byOutcome puts the devices of each outcome in the evidence, and says how many there are.
func (a *routingAnswer) byOutcome(res *prefixSearch) string {
	outs := map[string]any{}
	parts := make([]string, 0, len(res.rows))
	for _, k := range slices.Sorted(maps.Keys(res.rows)) {
		shown, total := result.CapRow(res.rows[k], maxRoutingDevices)
		outs[k] = map[string]any{"count": total, "devices": devicesOut(shown)}
		parts = append(parts, fmt.Sprintf("%d %s", total, k))
		if total > len(shown) {
			a.limit("outcome %s lists the first %d of %d devices", k, len(shown), total)
		}
	}
	a.detail["devices_by_outcome"] = outs
	return strings.Join(parts, ", ")
}

func (a *routingAnswer) trace(ctx context.Context, q *prefixRoutes, r routingInput) error {
	ask, others, err := a.traceOf(ctx, q, r)
	if err != nil {
		return err
	}
	paths, err := q.trace(ctx, ask)
	if err != nil {
		return err
	}
	ask = q.sent(ask)
	origin, to, source := originName(*ask.origin), deviceVRF(*ask.router), "from the search"
	if r.OriginatedFrom != nil {
		origin, source = origin+", the origin as given,", "as given"
	}
	a.detail["originated_from"], a.detail["outcome"] = originOut(*ask.origin, source), ask.outcome
	if len(paths) == 0 {
		why := "Forward returned no path, which does not say that the router lacks the prefix: it also leaves out paths that loop or hold a hop it cannot describe"
		if len(others) > 0 {
			why += fmt.Sprintf("; only that origin was tried, and the search also found %s: give routing.originated_from to trace one", strings.Join(others, ", "))
		}
		return &routingUnknown{fmt.Sprintf("No propagation path of %s from %s to %s with outcome %s was returned", r.Prefix, origin, to, ask.outcome), why}
	}
	a.entersHere(*ask.origin)
	out := make([][]map[string]any, len(paths))
	for i, p := range paths {
		for _, n := range p {
			out[i] = append(out[i], map[string]any{"device": n.Device, "vrf": n.VRF, "as_number": n.ASNumber, "protocol": n.Protocol, "import_policies": n.ImportPolicyNames, "export_policies": n.ExportPolicyNames})
		}
	}
	a.detail["paths"] = out
	a.finding = fmt.Sprintf("%d propagation path(s) of %s from %s to %s with outcome %s", len(paths), r.Prefix, origin, to, ask.outcome)
	if r.View == "details" {
		return a.details(ctx, q, r, paths)
	}
	return nil
}

func (a *routingAnswer) details(ctx context.Context, q *prefixRoutes, r routingInput, paths [][]domain.RoutingNode) error {
	if r.Path < 0 || r.Path >= len(paths) {
		return fmt.Errorf("%w: routing.path %d is outside the %d path(s) found", ErrInvalidInput, r.Path, len(paths))
	}
	p := paths[r.Path]
	hop := len(p) - 1
	if r.Hop != nil {
		hop = *r.Hop
	}
	if hop < 0 || hop >= len(p) {
		return fmt.Errorf("%w: routing.hop %d is outside the %d hop(s) of path %d", ErrInvalidInput, hop, len(p), r.Path)
	}
	d, err := q.details(ctx, r.Prefix, p, hop)
	if err != nil {
		return err
	}
	a.detail["hop"] = map[string]any{"path": r.Path, "index": hop, "device": d.Device, "vrf": d.VRF, "attributes": d.Attributes, "policies": d.Policies}
	if len(d.nodeAttributes) > 0 {
		a.detail["hop"].(map[string]any)["node_attributes"] = d.nodeAttributes
	}
	a.finding = fmt.Sprintf("Route details of %s on %s (path %d, hop %d); %s", r.Prefix, d.Device, r.Path, hop, a.finding)
	a.limits = append(a.limits, "attributes and policies are Forward's raw answer: BGP attributes (asPath, localPref, med, communities, origin, next hop) and the policy rules that matched, by rule type")
	return nil
}

func (a *routingAnswer) device(ctx context.Context, q *prefixRoutes, r routingInput) error {
	d, err := q.device(ctx, r.Device, r.Prefix)
	if err != nil {
		return err
	}
	a.limits = append(a.limits, d.limits...)
	a.detail["device"] = map[string]any{"name": d.name, "vendor": d.vendor, "model": d.model, "vrfs": d.vrfs}
	received := "no VRF received it by BGP"
	if d.received > 0 {
		received = fmt.Sprintf("%d VRF(s) received it by BGP", d.received)
	}
	a.finding = fmt.Sprintf("%s for %s: %s; the more-specific installed routes are listed per VRF", d.name, r.Prefix, received)
	return nil
}

func (a *routingAnswer) installed(ctx context.Context, q *prefixRoutes, r routingInput) error {
	limit := r.Limit
	if limit <= 0 {
		limit = 200
	}
	ip, err := q.installed(ctx, domain.RoutingInstalledOptions{Device: strings.TrimSpace(r.Device), Vendors: r.Vendors, Limit: limit})
	if err != nil {
		return err
	}
	a.detail["total_prefix_count"] = ip.TotalPrefixCount
	a.detail["nodes"] = ip.Nodes
	a.finding = fmt.Sprintf("%d BGP prefix(es) installed, %d node(s) listed", ip.TotalPrefixCount, len(ip.Nodes))
	a.limits = append(a.limits, fmt.Sprintf("the list is capped at %d prefixes (routing.limit)", limit))
	return nil
}

// traceOf is the trace the input asks for, with the origin and the outcome taken from a search when they were not given, and the origins that the search found and that are not traced.
func (a *routingAnswer) traceOf(ctx context.Context, q *prefixRoutes, r routingInput) (ask prefixQuestion, others []string, err error) {
	ask = r.question()
	asked := ask // what the search named
	asked.origin = nil
	found, err := a.protocolOfOrigin(ctx, q, &ask)
	if err != nil || found == nil && ask.origin != nil && ask.outcome != "" {
		return ask, nil, err
	}
	if found == nil {
		asked = ask
		if found, err = a.searchFor(ctx, q, &asked); err != nil {
			return ask, nil, err
		}
	}
	var origins []domain.DeviceVRFProtocol // those of a search that named no origin
	if asked.origin == nil {
		origins = q.traceable(found.origins)
	}
	outcomes := found.outcomesOf(asked)
	if len(outcomes) > 1 && ask.origin != nil && asked.origin == nil { // each outcome may come from another origin: ask about this one
		asked = ask
		if found, err = a.searchFor(ctx, q, &asked); err != nil {
			return ask, nil, err
		}
		outcomes = found.outcomesOf(asked)
	}
	a.limits = append(a.limits, found.leftOut()...)
	if ask.outcome, err = oneOutcome(asked, outcomes); err != nil {
		return ask, nil, err
	}
	if ask.origin == nil {
		if len(origins) == 0 {
			return ask, nil, &routingUnknown{fmt.Sprintf("Forward named no origin for %s%s", asked.prefix, asked.narrowed()),
				"a trace starts at an origin, so nothing was traced; give routing.originated_from to trace from a device"}
		}
		first := slices.IndexFunc(origins, func(o domain.DeviceVRFProtocol) bool { return q.family == bgpFamily || o.Protocol != "" })
		if first < 0 {
			return ask, nil, withoutName(origins, ask.prefix)
		}
		ask.origin = &origins[first]
	}
	for _, o := range origins {
		if !strings.EqualFold(o.Device, ask.origin.Device) || o.VRF != ask.origin.VRF || o.Protocol != ask.origin.Protocol {
			others = append(others, originName(o))
		}
	}
	switch {
	case r.OriginatedFrom == nil && r.Outcome == "":
		a.limit("the origin and outcome were taken from the search (origin %s, outcome %s); give routing.originated_from and routing.outcome to trace another", originName(*ask.origin), ask.outcome)
	case r.OriginatedFrom == nil:
		a.limit("the origin was taken from the search (%s); give routing.originated_from to trace another", originName(*ask.origin))
	case r.Outcome == "":
		a.limit("the outcome was taken from the search (%s); give routing.outcome to trace another", ask.outcome)
	}
	if r.OriginatedFrom == nil && len(others) > 0 {
		a.limit("%d more origin(s) of the prefix were found and not traced: %s", len(others), strings.Join(others, ", "))
	}
	return ask, others, nil
}

// searchFor is a search whose rows a trace is taken from. The question becomes the one that was sent.
func (a *routingAnswer) searchFor(ctx context.Context, q *prefixRoutes, asked *prefixQuestion) (*prefixSearch, error) {
	found, err := q.search(ctx, *asked)
	if err != nil {
		return nil, err
	}
	*asked = q.sent(*asked)
	return found, found.nothing(*asked, q.snapshot)
}

// oneOutcome is the outcome to trace, or why none can be chosen.
func oneOutcome(asked prefixQuestion, outcomes []string) (string, error) {
	switch len(outcomes) {
	case 1:
		return outcomes[0], nil
	case 0:
		return "", &routingUnknown{fmt.Sprintf("Forward's routing app returned no BGP row of the router for %s%s", asked.prefix, asked.narrowed()),
			"the outcome of the prefix there is missing, so nothing was traced; check routing.router.vrf (a VRF name is matched exactly), or run view search with the prefix alone to see the devices that have it"}
	}
	return "", &routingUnknown{fmt.Sprintf("%s%s has more than one outcome: %s", asked.prefix, asked.narrowed(), strings.Join(outcomes, ", ")),
		"nothing was traced, since each outcome has its own paths; give routing.outcome to choose one"}
}

func deviceVRF(d domain.DeviceVRF) string { return fmt.Sprintf("%s (VRF %s)", d.Device, d.VRF) }

func devicesOut(d []domain.RoutingDevice) []map[string]any {
	out := make([]map[string]any, 0, len(d))
	for _, x := range d {
		out = append(out, map[string]any{"device": x.Device, "vrf": x.VRF, "protocol": x.Protocol})
	}
	return out
}

// nameOrigins names the first origins with their VRF and protocol, and says how many more there are.
func nameOrigins(origins []domain.DeviceVRFProtocol, none string) string {
	if len(origins) == 0 {
		return none
	}
	shown, total := result.CapRow(origins, 5)
	names := make([]string, 0, len(shown)+1)
	for _, o := range shown {
		names = append(names, originName(o))
	}
	if total > len(shown) {
		names = append(names, fmt.Sprintf("and %d more", total-len(shown)))
	}
	return strings.Join(names, ", ")
}
