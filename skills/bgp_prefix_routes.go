package skills

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/session"
)

// prefixRoutes reads Forward's routing app. A build serves it under rp-prefix-*, bgp-prefix-* or both. The rp routes are asked first, and the bgp routes only when the first call finds the rp
// one not served: the bgp routes of a build that has both take bodies that the SDK's bgp methods do not send. The family of the first answer is kept, so one result never mixes the two.
type prefixRoutes struct {
	api               *session.API
	network, snapshot string
	family            string   // the family of the run, settled by its first call: rpFamily or bgpFamily
	refused           []string // the routes that were not served before anything was read
	read              string   // what was read: a family or installedRoutes; empty until a route answered
}

const (
	bgpFamily       = "bgp-prefix"
	rpFamily        = "rp-prefix"
	installedRoutes = "bgp-installed-prefixes"
	bgpProtocol     = "BGP"
)

// routeNotServed is a build that has none of the routes tried.
type routeNotServed struct{ tried []string }

func (e *routeNotServed) Error() string {
	return "Forward does not serve " + strings.Join(e.tried, " or ")
}

// missing is the error for a route that the build does not serve. It names the routes refused before it when nothing was read.
func (q *prefixRoutes) missing(route string) error {
	if q.read != "" {
		return &routeNotServed{[]string{route}}
	}
	return &routeNotServed{append(q.refused, route)}
}

// askRP makes one call on the rp routes. served is false, with no error, when this is the first call of the run and the build has no such route: the run goes on with the bgp routes.
func askRP[T any](q *prefixRoutes, call string, rp func() (T, error)) (out T, served bool, err error) {
	var none T
	if q.family == bgpFamily {
		return none, false, nil
	}
	out, err = rp()
	switch {
	case !errors.Is(err, domain.ErrEndpointNotServed):
		q.family = rpFamily
		if err == nil {
			q.read = rpFamily
		}
		return out, true, err
	case q.family == rpFamily:
		return none, true, q.missing(rpFamily + "-" + call)
	}
	q.family, q.refused = bgpFamily, append(q.refused, rpFamily+"-"+call)
	return none, false, nil
}

// askFamily makes one call in the family of the run.
func askFamily[T any](q *prefixRoutes, call string, rp, bgp func() (T, error)) (T, error) {
	out, served, err := askRP(q, call, rp)
	if served {
		return out, err
	}
	out, err = bgp()
	if errors.Is(err, domain.ErrEndpointNotServed) {
		return out, q.missing(bgpFamily + "-" + call)
	}
	if err == nil {
		q.read = bgpFamily
	}
	return out, err
}

// prefixQuestion is what a search or a trace is asked about.
type prefixQuestion struct {
	prefix, outcome string
	router          *domain.DeviceVRF
	origin          *domain.DeviceVRFProtocol // the protocol is empty while it is not known
}

// narrowed says what the question names besides the prefix; empty when it names nothing else.
func (p prefixQuestion) narrowed() string {
	said := ""
	if p.router != nil {
		said += " on " + deviceVRF(*p.router)
	}
	if p.outcome != "" {
		said += " with outcome " + p.outcome
	}
	if p.origin != nil {
		said += " from origin " + originName(*p.origin)
	}
	return said
}

func originName(o domain.DeviceVRFProtocol) string {
	if o.Protocol == "" {
		return fmt.Sprintf("%s (VRF %s)", o.Device, o.VRF)
	}
	return fmt.Sprintf("%s (VRF %s, %s)", o.Device, o.VRF, o.Protocol)
}

// prefixSearch is a search answer. Its rows are those of BGP routers; others counts the rows left out, of these protocols. Its origins are all that Forward named, in a fixed order.
type prefixSearch struct {
	origins   []domain.DeviceVRFProtocol
	rows      map[string][]domain.RoutingDevice // by outcome
	others    int
	protocols []string
}

func originsOf(list []domain.RoutingDevice) []domain.DeviceVRFProtocol {
	out := make([]domain.DeviceVRFProtocol, 0, len(list))
	for _, d := range list {
		out = append(out, domain.DeviceVRFProtocol{Device: d.Device, VRF: firstNonEmpty(d.VRF, "default"), Protocol: d.Protocol})
	}
	slices.SortFunc(out, func(a, b domain.DeviceVRFProtocol) int {
		return cmp.Or(strings.Compare(a.Device, b.Device), strings.Compare(a.VRF, b.VRF), strings.Compare(a.Protocol, b.Protocol))
	})
	return out
}

// bgpRows is the search answer of the rp routes with the rows of BGP routers only.
func bgpRows(res *domain.RoutingPrefixSearchResult) *prefixSearch {
	p := &prefixSearch{origins: originsOf(res.Origin), rows: map[string][]domain.RoutingDevice{}}
	for outcome, rows := range res.DevicesByOutcome {
		for _, d := range rows {
			if strings.EqualFold(d.Protocol, bgpProtocol) {
				p.rows[outcome] = append(p.rows[outcome], d)
				continue
			}
			p.others++
			p.protocols = addProtocol(p.protocols, d.Protocol)
		}
	}
	return p
}

// noProtocol stands, in a list that a person reads, for a protocol that Forward did not name.
const noProtocol = "no named protocol"

// addProtocol adds a protocol to a sorted list of them.
func addProtocol(list []string, protocol string) []string {
	protocol = firstNonEmpty(protocol, noProtocol)
	if at, found := slices.BinarySearch(list, protocol); !found {
		return slices.Insert(list, at, protocol)
	}
	return list
}

// leftOut is the limit that says what the answer does not hold.
func (p *prefixSearch) leftOut() []string {
	if p.others == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%d row(s) of routers of other protocols (%s) were left out: this answers about BGP routers only", p.others, strings.Join(p.protocols, ", "))}
}

// nothing is the answer when no BGP row came back, and nil when one did. A question that named a router, an outcome or an origin says nothing about the prefix elsewhere.
func (p *prefixSearch) nothing(asked prefixQuestion, snapshot string) error {
	if len(p.rows) > 0 || p.others == 0 && len(p.origins) > 0 {
		return nil
	}
	narrowed := asked.narrowed()
	switch {
	case narrowed != "" && p.others > 0:
		return &routingUnknown{fmt.Sprintf("Forward's routing app returned no BGP row for %s%s in snapshot %s", asked.prefix, narrowed, snapshot),
			"only rows of " + strings.Join(p.protocols, ", ") + " came back for that question; it says nothing about the prefix on other devices or with other outcomes and origins"}
	case narrowed != "":
		var elsewhere []string
		if asked.router != nil {
			elsewhere = append(elsewhere, "on other devices", "in another VRF of this one", "on this one by another protocol")
		}
		if asked.outcome != "" {
			elsewhere = append(elsewhere, "with another outcome")
		}
		if asked.origin != nil {
			elsewhere = append(elsewhere, "from another origin")
		}
		return &routingUnknown{fmt.Sprintf("Forward's routing app returned no BGP row for %s%s in snapshot %s", asked.prefix, narrowed, snapshot),
			"that is an answer to this question only: the prefix may be " + strings.Join(elsewhere, ", or ") + "; run view search with the prefix alone to see where it is"}
	case p.others > 0:
		return &routingUnknown{fmt.Sprintf("Forward's routing app has no BGP data for %s in snapshot %s", asked.prefix, snapshot),
			"only rows of " + strings.Join(p.protocols, ", ") + " came back: the prefix is in this snapshot's model, not by BGP"}
	}
	return &routingUnknown{fmt.Sprintf("Forward's routing app has no BGP data for %s in snapshot %s", asked.prefix, snapshot),
		"no origin and no outcome came back: the prefix is not in the BGP model of this snapshot (or it is not BGP); nothing is known about it from here"}
}

// outcomesOf is the outcomes the prefix has on the router of the question, sorted: the one the question names, or all. Forward finds a device ignoring case and a VRF exactly.
func (p *prefixSearch) outcomesOf(asked prefixQuestion) []string {
	var found []string
	for _, outcome := range slices.Sorted(maps.Keys(p.rows)) {
		if (asked.outcome == "" || asked.outcome == outcome) && slices.ContainsFunc(p.rows[outcome], func(d domain.RoutingDevice) bool {
			return strings.EqualFold(d.Device, asked.router.Device) && firstNonEmpty(d.VRF, "default") == asked.router.VRF
		}) {
			found = append(found, outcome)
		}
	}
	return found
}

func asBGP(d *domain.DeviceVRF) *domain.DeviceVRFProtocol {
	if d == nil {
		return nil
	}
	return &domain.DeviceVRFProtocol{Device: d.Device, VRF: d.VRF, Protocol: bgpProtocol}
}

// sent is the question as the family of the run takes it: the bgp routes are given an origin by device and VRF only, so an answer read from them claims no protocol for it.
func (q *prefixRoutes) sent(ask prefixQuestion) prefixQuestion {
	if q.family == bgpFamily && ask.origin != nil {
		ask.origin = &domain.DeviceVRFProtocol{Device: ask.origin.Device, VRF: ask.origin.VRF}
	}
	return ask
}

// traceable is the origins a trace can tell apart, in their order: on the bgp routes two protocols of one device VRF are one.
func (q *prefixRoutes) traceable(origins []domain.DeviceVRFProtocol) []domain.DeviceVRFProtocol {
	if q.family != bgpFamily {
		return origins
	}
	out := slices.Clone(origins)
	for i := range out {
		out[i].Protocol = ""
	}
	return slices.Compact(out)
}

func withoutProtocol(d *domain.DeviceVRFProtocol) *domain.DeviceVRF {
	if d == nil {
		return nil
	}
	return &domain.DeviceVRF{Device: d.Device, VRF: d.VRF}
}

func (q *prefixRoutes) rpSearch(ctx context.Context, ask prefixQuestion) func() (*prefixSearch, error) {
	return func() (*prefixSearch, error) {
		res, _, err := q.api.Routing.RPPrefixSearch(ctx, q.network, q.snapshot, domain.RPPrefixSearch{Prefix: ask.prefix, Router: asBGP(ask.router), OriginatedFrom: ask.origin, Outcome: ask.outcome})
		if err != nil {
			return nil, err
		}
		return bgpRows(res), nil
	}
}

func (q *prefixRoutes) search(ctx context.Context, ask prefixQuestion) (*prefixSearch, error) {
	return askFamily(q, "search", q.rpSearch(ctx, ask), func() (*prefixSearch, error) {
		res, _, err := q.api.Routing.PrefixSearch(ctx, q.network, q.snapshot, domain.RoutingPrefixSearch{Prefix: ask.prefix, Router: ask.router, OriginatedFrom: withoutProtocol(ask.origin), Outcome: ask.outcome})
		if err != nil {
			return nil, err
		}
		p := &prefixSearch{origins: originsOf(res.Origin), rows: map[string][]domain.RoutingDevice{}}
		for outcome, rows := range res.DevicesByOutcome {
			if len(rows) > 0 {
				p.rows[outcome] = rows
			}
		}
		return p, nil
	})
}

// searchOrigins is a search for the protocols of an origin, which only the rp routes need: served is false on a build without them.
func (q *prefixRoutes) searchOrigins(ctx context.Context, ask prefixQuestion) (found *prefixSearch, served bool, err error) {
	return askRP(q, "search", q.rpSearch(ctx, ask))
}

func (q *prefixRoutes) trace(ctx context.Context, ask prefixQuestion) ([][]domain.RoutingNode, error) {
	return askFamily(q, "trace", func() ([][]domain.RoutingNode, error) {
		paths, _, err := q.api.Routing.RPPrefixTrace(ctx, q.network, q.snapshot, domain.RPPrefixTrace{Prefix: ask.prefix, Router: *asBGP(ask.router), OriginatedFrom: *ask.origin, Outcome: ask.outcome})
		return paths, err
	}, func() ([][]domain.RoutingNode, error) {
		paths, _, err := q.api.Routing.PrefixTrace(ctx, q.network, q.snapshot, domain.RoutingTraceRequest{Prefix: ask.prefix, Router: *ask.router, OriginatedFrom: *withoutProtocol(ask.origin), Outcome: ask.outcome})
		return paths, err
	})
}

// hopDetails is the route at one hop. Only the rp routes give the attributes of the node beside those of the route.
type hopDetails struct {
	*domain.RoutingPrefixDetails
	nodeAttributes json.RawMessage
}

// details reads the route at one hop of a path. The hops around it go with it: the two before give the import policies, the next one the export policies.
func (q *prefixRoutes) details(ctx context.Context, prefix string, path []domain.RoutingNode, hop int) (*hopDetails, error) {
	at := func(i int) *domain.RoutingNode {
		if i < 0 || i >= len(path) {
			return nil
		}
		return &path[i]
	}
	return askFamily(q, "details", func() (*hopDetails, error) {
		var refs [4]*domain.RPNodeRef // the hop, the one before, the one before that, the next
		for i, n := range []int{hop, hop - 1, hop - 2, hop + 1} {
			node := at(n)
			if node == nil {
				continue
			}
			ref, err := node.Ref()
			if err != nil {
				return nil, &routingUnknown{fmt.Sprintf("The route details of %s on %s could not be asked for", prefix, path[hop].Device),
					fmt.Sprintf("hop %d (%s, VRF %s) came back without a node key, so Forward cannot be asked about it; leaving it out would hide the policies that applied there", n, node.Device, node.VRF)}
			}
			refs[i] = &ref
		}
		d, _, err := q.api.Routing.RPPrefixDetails(ctx, q.network, q.snapshot,
			domain.RPPrefixDetailsRequest{Prefix: prefix, Node: *refs[0], PreviousNode: refs[1], PreviousPreviousNode: refs[2], NextNode: refs[3]})
		if err != nil {
			return nil, err
		}
		return &hopDetails{&domain.RoutingPrefixDetails{Prefix: d.Prefix, Device: path[hop].Device, VRF: path[hop].VRF, Attributes: d.Attributes, Policies: d.Policies}, d.NodeAttributes}, nil
	}, func() (*hopDetails, error) {
		d, _, err := q.api.Routing.PrefixDetails(ctx, q.network, q.snapshot,
			domain.RoutingPrefixDetailsRequest{Prefix: prefix, Node: path[hop], PreviousNode: at(hop - 1), PreviousPreviousNode: at(hop - 2), NextNode: at(hop + 1)})
		if err != nil {
			return nil, err
		}
		return &hopDetails{RoutingPrefixDetails: d}, nil
	})
}

// devicePrefix is what one device has for a prefix: vrfs as Forward gave them (BGP advertisements only), received counting those that have one to show.
type devicePrefix struct {
	name, vendor, model string
	vrfs                any
	received            int
	limits              []string
}

// device asks the rp view first: only that one tells a prefix view from the plain device that a build without the view answers.
func (q *prefixRoutes) device(ctx context.Context, device, prefix string) (*devicePrefix, error) {
	rp, _, err := q.api.Routing.RPDevicePrefixInfo(ctx, q.network, q.snapshot, device, prefix)
	if err == nil && len(rp.VRFs) == 0 {
		return nil, noVRFs(device, "rp-prefix-info")
	}
	if err == nil {
		q.read = rpFamily
		return bgpDevicePrefix(rp), nil
	}
	if !errors.Is(err, domain.ErrEndpointNotServed) {
		return nil, err
	}
	d, _, err := q.api.Routing.DevicePrefixInfo(ctx, q.network, q.snapshot, device, prefix)
	if err != nil && !errors.Is(err, domain.ErrEndpointNotServed) {
		return nil, err
	}
	if err != nil || len(d.VRFs) == 0 {
		return nil, noVRFs(device, "rp-prefix-info and bgp-prefix-info")
	}
	q.read = bgpFamily
	out := &devicePrefix{name: d.Device, vendor: d.Vendor, model: d.Model, vrfs: d.VRFs}
	for _, v := range d.VRFs {
		if len(v.RecvAdvertisements) > 0 {
			out.received++
		}
	}
	return out, nil
}

// noVRFs is a device answer that holds no VRF: the plain device of a build without the view, or a prefix that Forward does not model.
func noVRFs(device, views string) error {
	return &routingUnknown{fmt.Sprintf("Forward gave no prefix view of %s", device),
		"the device view " + views + " was tried and no VRF came back: the prefix may not be modeled, or this build may not have the view; that says nothing about the prefix on the device"}
}

func bgpDevicePrefix(d *domain.RPDevicePrefixInfo) *devicePrefix {
	out := &devicePrefix{name: d.Device, vendor: d.Vendor, model: d.Model}
	others, protocols := 0, []string(nil)
	vrfs := make([]domain.RPDeviceVRFPrefixInfo, 0, len(d.VRFs))
	for _, v := range d.VRFs {
		kept := make([]domain.RPReceivedPrefix, 0, len(v.RecvAdvertisements))
		for _, a := range v.RecvAdvertisements {
			if strings.EqualFold(a.Protocol, bgpProtocol) {
				kept = append(kept, a)
				continue
			}
			others++
			protocols = addProtocol(protocols, a.Protocol)
		}
		if len(kept) > 0 {
			out.received++
		}
		v.RecvAdvertisements = kept
		vrfs = append(vrfs, v)
	}
	out.vrfs = vrfs
	out.limits = append(out.limits, "Forward names no protocol for the more-specific installed routes of this view: they may not be BGP")
	if others > 0 {
		out.limits = append(out.limits, fmt.Sprintf("%d advertisement(s) received by other protocols (%s) were left out: this answers about BGP only", others, strings.Join(protocols, ", ")))
	}
	return out
}

func (q *prefixRoutes) installed(ctx context.Context, options domain.RoutingInstalledOptions) (*domain.RoutingInstalledPrefixes, error) {
	ip, _, err := q.api.Routing.InstalledPrefixes(ctx, q.network, q.snapshot, options)
	if errors.Is(err, domain.ErrEndpointNotServed) {
		return nil, &routeNotServed{[]string{installedRoutes}}
	}
	if err == nil {
		q.read = installedRoutes
	}
	return ip, err
}
